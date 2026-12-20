package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOpenAIQUICRouting(t *testing.T) {
	prior := sniffProtocolRules
	t.Cleanup(func() { sniffProtocolRules = prior })
	sniffProtocolRules = "on"
	nodes := subscriptionFixture(t)
	cfg := Settings{Device: "192.0.2.28", Default: "proxy", Selected: "Test HTTP", Ports: PortScope{UDPBypass: "8443,443"}, Rules: []Rule{
		{Kind: "DOMAIN-SUFFIX", Value: "example.test", Enabled: true, Exit: "proxy"},
		{Kind: "DOMAIN", Value: "auth.openai.com", Enabled: true, Exit: "node:Test HTTP", Network: "tcp,udp", Protocol: "http tls quic", Inbound: "tproxy"},
		{Kind: "DOMAIN-SUFFIX", Value: "notopenai.com", Enabled: true, Exit: "proxy"},
		{Kind: "DOMAIN-SUFFIX", Value: "chatgpt.com", Enabled: true, Exit: "proxy", Network: "tcp"},
	}}
	dir := t.TempDir()
	original, err := buildConfig(cfg, nodes, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg.OpenAIQUIC = true
	got, err := buildConfig(cfg, nodes, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	rules := got["rules"].([]string)
	want := []string{
		"AND,((SRC-IP-CIDR,192.0.2.28/32),(IN-TYPE,TPROXY),(NETWORK,UDP),(DST-PORT,443),(SNIFF-PROTOCOL,quic),(DOMAIN,auth.openai.com)),Test HTTP",
		"AND,((SRC-IP-CIDR,192.0.2.28/32),(IN-TYPE,TPROXY),(NETWORK,UDP),(DST-PORT,443)),DIRECT",
	}
	want = append(want, original["rules"].([]string)...)
	if !reflect.DeepEqual(rules, want) {
		t.Fatalf("wrong scope, order, fallback or existing rules: %v", rules)
	}
	if !reflect.DeepEqual(got["sniffer"], original["sniffer"]) {
		t.Fatal("unexpected change to existing sniffing ports")
	}
	if binary := os.Getenv("TEST_MIHOMO_PROTOCOL"); binary != "" {
		path := filepath.Join(dir, "core.json")
		if err := writeJSON(path, got); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(binary, "-t", "-d", dir, "-f", path).CombinedOutput(); err != nil {
			t.Fatalf("core rejected scoped config: %v\n%s", err, out)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*Settings)
	}{
		{"missing source", func(s *Settings) { s.Device = "" }},
		{"injection via source", func(s *Settings) { s.Device = "192.0.2.28),DIRECT" }},
		{"no UDP/443 bypass", func(s *Settings) { s.Ports.UDPBypass = "1443" }},
		{"disabled proxy rule", func(s *Settings) { s.Rules[1].Enabled = false }},
		{"TLS-only", func(s *Settings) { s.Rules[1].Protocol = "tls" }},
		{"direct only", func(s *Settings) { s.Rules[1].Exit = "direct" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := cfg
			changed.Rules = append([]Rule(nil), cfg.Rules...)
			tc.change(&changed)
			if _, err := buildConfig(changed, nodes, dir, ""); err == nil {
				t.Fatal("accepted invalid opt-in")
			}
		})
	}
	sniffProtocolRules = "off"
	if _, err := buildConfig(cfg, nodes, dir, ""); err == nil {
		t.Fatal("accepted opt-in with stock core")
	}
}

func TestOpenAIQUICFirewallScope(t *testing.T) {
	lan := scope{device: "192.0.2.28", iface: "br-lan", router: true, ports: PortScope{TCP: "80,443", UDPBypass: "3478,443"}}
	baseNft, baseLegacy, baseOutput := captureRules(lan), divert4.install(lan), output4.install(lan)
	lan.openAIQUIC = true
	// The sole change in both firewall backends is removal of 443 from
	// the bypass list after the interface and source guards in PREROUTING.
	if got := captureRules(lan); got != strings.Replace(baseNft, "divert udp dport { 3478,443 }", "divert udp dport { 3478 }", 1) {
		t.Fatal("fw4 changed something beyond the LAN UDP/443 exception")
	}
	if got := divert4.install(lan); got != strings.Replace(baseLegacy, "--dports 3478,443", "--dports 3478", 1) || output4.install(lan) != baseOutput {
		t.Fatal("fw3 changed something beyond the LAN UDP/443 exception")
	}
	for _, hook := range []string{"PREROUTING", "OUTPUT"} {
		dump := "*mangle\n-A " + hook + " -p udp --dport 443 -j TPROXY\nCOMMIT"
		if err := legacyScopeConflict(dump, lan, false); (err != nil) != (hook == "PREROUTING") {
			t.Fatalf("wrong conflict scope for %s: %v", hook, err)
		}
	}
	lan.ports.UDPBypass = "443"
	if lan.udpBypass(false) != "" || lan.udpBypass(true) != "443" {
		t.Fatal("single-port bypass produced an invalid empty rule or modified OUTPUT")
	}
}
