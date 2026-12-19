package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestAdvancedRouting(t *testing.T) {
	nodes := subscriptionFixture(t)
	group := SpeedGroup{Name: "Lab latency", URL: "https://probe.example.test/204", Interval: "180", Tolerance: "45", Members: nodeNames(nodes)}
	id := speedID(group)
	ref := "test:" + id
	cfg := Settings{Default: "direct", Selected: "Test HTTP", Router: true, DNS: &DNSSettings{
		Direct: "192.0.2.53:5353", Remote: "https://doh.example.test/dns-query", ViaProxy: true,
		DirectFor: []string{"+.direct.example.test"}, Hosts: []string{"static.example.test=192.0.2.9"},
	}, Rules: []Rule{
		{Kind: "DOMAIN-SUFFIX", Value: "example.test", Network: "tcp", Inbound: "tproxy", Exit: ref, Enabled: true},
		{Kind: "DOMAIN-SUFFIX", Value: "example.test", Exit: "direct", Enabled: true},
		{Kind: "DOMAIN", Value: "unavailable.test", Exit: "test:unavailable"},
	}}
	dir := t.TempDir()
	snapshot := Snapshot{Settings: cfg, Nodes: nodes, Tests: []SpeedGroup{group, {Name: "empty"}}}
	out, err := compileConfig(&snapshot, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"AND,((DOMAIN-SUFFIX,example.test),(NETWORK,tcp),(IN-TYPE,TPROXY))," + speedPrefix + id,
		"DOMAIN-SUFFIX,example.test,DIRECT", "MATCH,DIRECT"}
	if !reflect.DeepEqual(out["rules"], want) || out["routing-mark"] != bypassValue {
		t.Fatal(out["rules"])
	}
	groups := out["proxy-groups"].([]map[string]any)
	if len(groups) != 2 || groups[1]["type"] != "url-test" || groups[1]["lazy"] != true || groups[1]["interval"] != 180 || groups[1]["tolerance"] != 45 {
		t.Fatal("incorrect latency group compilation")
	}
	dns := out["dns"].(map[string]any)
	if !reflect.DeepEqual(dns["nameserver"], []string{"https://doh.example.test/dns-query#Sailvia%20Proxy"}) ||
		!reflect.DeepEqual(dns["nameserver-policy"], map[string]string{"+.direct.example.test": "udp://192.0.2.53:5353"}) ||
		!reflect.DeepEqual(out["hosts"], map[string][]string{"static.example.test": {"192.0.2.9"}}) || dns["fallback"] != nil {
		t.Fatal("split DNS did not keep upstreams separate")
	}
	// mihomo -t parses config, it does not start listeners or probes.
	if binary := os.Getenv("TEST_MIHOMO"); binary != "" {
		s := service{binary: binary, dir: dir, statePath: filepath.Join(dir, "state.json"), coreSocket: filepath.Join(dir, "core.sock")}
		if _, err := s.validate(&snapshot); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Rules = slices.Clone(cfg.Rules)
	cfg.Rules[0].Protocol = "http tls quic"
	snapshot.Settings = cfg
	if _, err := compileConfig(&snapshot, dir, ""); err == nil {
		t.Fatal("unsupported application protocol widened into an unconditional rule")
	}
	cfg.Rules[0].Enabled = false
	snapshot.Settings = cfg
	out, err = compileConfig(&snapshot, dir, "")
	if err != nil || len(out["proxy-groups"].([]map[string]any)) != 1 {
		t.Fatal("an unused group could send probes")
	}
	snapshot.Settings.Default = "test:" + speedID(snapshot.Tests[1])
	if _, err = compileConfig(&snapshot, dir, ""); err == nil {
		t.Fatal("empty groups must fail before an apply")
	}
}

func TestProtocolRuleGate(t *testing.T) {
	prior := sniffProtocolRules
	defer func() { sniffProtocolRules = prior }()
	dir := t.TempDir()
	// Mihomo checks the CN entry when validating a GeoSite file.
	field := func(n byte, data []byte) []byte { return append([]byte{n*8 + 2, byte(len(data))}, data...) }
	site := func(name, host string) []byte {
		domain := append([]byte{8, 3}, field(2, []byte(host))...)
		return field(1, append(field(1, []byte(name)), field(2, domain)...))
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), append(site("CN", "cn.example.test"), site("LAB", "api.example.test")...), 0600); err != nil {
		t.Fatal(err)
	}
	first := Rule{Kind: "GEOSITE", Value: "lab", Exit: "node:Test HTTP", Protocol: "http tls quic", Network: "tcp,udp", Inbound: "tproxy", Limited: true}
	second := first
	second.Kind, second.Value = "DOMAIN-SUFFIX", "example.test"
	old := Settings{Default: "direct", Ports: PortScope{UDPBypass: "443"}, Rules: []Rule{first, second}}
	nodes := subscriptionFixture(t)
	s := service{state: State{Draft: &old, Subscription: Subscription{Nodes: nodes}, PortLimit: &old.Ports}, dir: dir, statePath: filepath.Join(dir, "state.json")}
	cfg := old
	cfg.Rules = slices.Clone(old.Rules)
	cfg.Rules[0].Enabled, cfg.Rules[1].Enabled = true, true
	sniffProtocolRules = "off"
	if err := s.checkDraft(cfg); err == nil {
		t.Fatal("stock core must reject protocol-gated rules")
	}
	sniffProtocolRules = "on"
	if err := s.checkDraft(cfg); err != nil {
		t.Fatal(err)
	}
	out, err := buildConfig(cfg, nodes, dir, "")
	want := []string{"AND,((GEOSITE,lab),(IN-TYPE,TPROXY),(SNIFF-PROTOCOL,http/tls/quic)),Test HTTP",
		"AND,((DOMAIN-SUFFIX,example.test),(IN-TYPE,TPROXY),(SNIFF-PROTOCOL,http/tls/quic)),Test HTTP", "MATCH,DIRECT"}
	if err != nil || !reflect.DeepEqual(out["rules"], want) {
		t.Fatalf("invalid ordered protocol rules: %v", err)
	}
	if core := os.Getenv("TEST_MIHOMO_PROTOCOL"); core != "" {
		s.binary = core
		if _, err := s.validate(&Snapshot{Settings: cfg, Nodes: nodes}); err != nil {
			path := filepath.Join(dir, "debug.json")
			if writeErr := writeJSON(path, out); writeErr != nil {
				t.Fatal(writeErr)
			}
			diagnostic, _ := exec.Command(core, "-t", "-d", dir, "-f", path).CombinedOutput()
			t.Fatalf("synthetic config: %v\n%s", err, diagnostic)
		}
	}
	for _, proto := range []string{"", "tcp", "http http", "http,tls", "quic,REJECT"} {
		unsafe := cfg
		unsafe.Rules = slices.Clone(cfg.Rules)
		unsafe.Rules[0].Protocol = proto
		if proto == "" {
			unsafe.Rules[0].Limited = false
		}
		if err := s.checkDraft(unsafe); err == nil {
			t.Fatal("accepted widening an existing rule")
		}
	}
}

func TestDNSFixedRoutePolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), []byte{1}, 0600); err != nil {
		t.Fatal(err)
	}
	const pinned = "固定出口 · Lab"
	node := map[string]any{"name": pinned, "type": "socks5", "server": "192.0.2.1", "port": 1080}
	dns := DNSSettings{Direct: "192.0.2.53", Remote: "https://doh.example.test/dns-query", ViaProxy: true,
		DirectFor: []string{"geosite:cn", "+.direct.example.test"},
		Routes:    []DNSRoute{{"geosite:video", "node:" + pinned}, {"+.media.example.test", "node:" + pinned}}}
	settings := Settings{Default: "proxy", Selected: "Lab Default", DNS: &dns}
	def := map[string]any{"name": "Lab Default", "type": "socks5", "server": "192.0.2.2", "port": 1080}
	cfg, err := buildConfig(settings, []map[string]any{def, node}, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	resolvers := cfg["dns"].(map[string]any)
	policy := resolvers["nameserver-policy"].(orderedDNSPolicy)
	names := []string{"geosite:video", "+.media.example.test", "geosite:cn", "+.direct.example.test"}
	for i, entry := range policy {
		if entry.match != names[i] || (i < 2 && !strings.HasSuffix(entry.resolver, "#%E5%9B%BA%E5%AE%9A%E5%87%BA%E5%8F%A3%20%C2%B7%20Lab")) ||
			(i >= 2 && entry.resolver != "192.0.2.53") {
			t.Fatal("fixed query policy did not retain order and egress")
		}
	}
	if len(policy) != len(names) || !reflect.DeepEqual(resolvers["nameserver"], []string{"https://doh.example.test/dns-query#Sailvia%20Proxy"}) {
		t.Fatal("fixed policy unexpectedly replaced the default DNS route")
	}
	if err := (State{Draft: &settings}).checkReferences(map[string]bool{"Lab Default": true}); err == nil {
		t.Fatal("refresh removed a node referenced by DNS")
	}
	for _, route := range []DNSRoute{{"geosite:cn", "node:" + pinned}, {"bad/path", "node:" + pinned}, {"example.test", "node:missing"}, {"example.test", "proxy"}, {"example.test", "node:evil&other"}} {
		dns.Routes = []DNSRoute{route}
		if _, err := buildConfig(settings, []map[string]any{def, node}, dir, ""); err == nil {
			t.Fatal("unsafe or duplicate fixed DNS policy accepted")
		}
	}
	dns.Remote = ""
	dns.ViaProxy = false
	dns.DirectFor = nil
	dns.Routes = []DNSRoute{{"example.test", "node:" + pinned}}
	if _, err := buildConfig(settings, []map[string]any{def, node}, dir, ""); err == nil {
		t.Fatal("fixed DNS policy accepted without a remote resolver")
	}
}

func TestDNSOptionSafety(t *testing.T) {
	cases := []DNSSettings{
		{Direct: "https://internal.test/path"}, {Remote: "https://127.0.0.1/dns-query"},
		{Remote: "https://public.test/dns-query?token=hidden"}, {Remote: "https://public.test/dns-query#upstream"},
		{Remote: "https://public.test/dns-query", ViaProxy: true}, {ViaProxy: true},
		{Remote: "https://public.test/dns-query", DirectFor: []string{"192.0.2.0/24"}},
		{Remote: "https://public.test/dns-query", DirectFor: []string{"geosite:missing"}},
		{Hosts: []string{"alias.test=secret.test"}}, {Hosts: []string{"alias.test=224.0.0.1"}},
	}
	for i, d := range cases {
		if _, err := buildConfig(Settings{Default: "direct", DNS: &d}, nil, t.TempDir(), ""); err == nil || strings.Contains(err.Error(), "token=hidden") {
			t.Fatalf("invalid or unredacted DNS option at %d", i)
		}
	}
	s := service{state: State{Draft: &Settings{Default: "direct"}}}
	d := DNSSettings{Hosts: []string{"sample.test=192.0.2.9"}}
	snapshot := Snapshot{Settings: Settings{Default: "direct", DNS: &d}, Tests: []SpeedGroup{{Name: "Lab", URL: "https://probe.test/204"}}}
	// Private probe URL is not part of the connection/status group view.
	s.state.Tests = snapshot.Tests
	w := &status{Tests: nil}
	s.state.describeFeeds(w)
	if len(w.Tests) != 1 || w.Tests[0].Configured || w.Tests[0].ID == "" {
		t.Fatal("unverified runtime group reported")
	}
	row := coreConnection{ID: "lab", Chains: []string{"Node A", speedPrefix + w.Tests[0].ID}}
	row.Metadata.Type = "TPROXY"
	row.Metadata.SourceIP = "192.0.2.28"
	path, ok := explainWithTests(row, "192.0.2.28", []string{"Node A"}, map[string]string{row.Chains[1]: "Lab"})
	if !ok || path.FixedExit || path.Exit != "Node A" || path.PolicyGroup != "Lab" {
		t.Fatal("the runtime did not distinguish a latency group from the actual exit")
	}
}

func TestRouterScopeRuleIsolation(t *testing.T) {
	lan := scope{iface: "br-lan", device: "192.0.2.28", subnets: []string{"192.0.2.0/24"}, ports: PortScope{TCP: "80,443", UDPBypass: "443"}}
	if rules := captureRules(lan); strings.Contains(rules, "hook output") || strings.Contains(rules, bypassMark) {
		t.Fatal("local capture was enabled without opt-in")
	}
	lan.router = true
	for _, spec := range []string{captureRules(lan), output4.install(lan)} {
		for _, required := range []string{bypassMark, "192.0.2.0/24", "17891", "17892", mark, "80,443", "443"} {
			if !strings.Contains(strings.ReplaceAll(spec, ", ", ","), required) {
				t.Fatalf("local capture omitted %q", required)
			}
		}
	}
}
