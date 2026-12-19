package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestCaptureRouteDump(t *testing.T) {
	for _, input := range []string{`[]`, `[{"dst":"default","dev":"wan0"},{"dst":"local","table":"255"},{"dst":"default","table":"999"}]`} {
		if err := checkRouteDump([]byte(input)); err != nil {
			t.Fatalf("failed to establish the capture table is free: %v", err)
		}
	}
	for _, input := range []string{`[{"dst":"default","table":"17891"}]`, `[{"dst":"default","table":17891}]`} {
		if err := checkRouteDump([]byte(input)); err == nil || !strings.Contains(err.Error(), "已被其他服务使用") {
			t.Fatalf("missed populated capture table: %v", err)
		}
	}
	for _, input := range []string{``, `null`, `{}`, `[{}]`, `[{"dst":"default","table":"unresolved"}]`, `[{"dst":"default","table":null}]`, `[]\nnot JSON`} {
		if err := checkRouteDump([]byte(input)); err == nil || !strings.Contains(err.Error(), "格式不明") {
			t.Fatalf("unexpected readback accepted: %q -> %v", input, err)
		}
	}
}

func TestFW3PolicyCoexistence(t *testing.T) {
	lan := &scope{iface: "br-lan", device: "192.0.2.28"}
	other := "0: from all lookup local\n1001: from all iif eth1 lookup 1\n2001: from all fwmark 0x100/0x3f00 lookup 1\n2061: from all fwmark 0x3d00/0x3f00 blackhole\n32766: from all lookup main\n32767: from all lookup default\n"
	if err := checkPolicyRules(other, false, true, lan); err != nil {
		t.Fatal(err)
	}
	if err := checkPolicyRules(other, false, false, lan); err == nil {
		t.Fatal("unexpected fw4 policy change")
	}
	own := "100: from all fwmark 0x40000000/0x40000000 lookup 17891\n"
	if err := checkPolicyRules(other+own, true, true, lan); err != nil {
		t.Fatal(err)
	}
	if err := checkPolicyRules(other+"50: from all iif eth1 lookup 1\n", false, true, lan); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{own, "100: from all lookup 1\n", "999: from all fwmark 0x50535732 lookup 999\n",
		"2010: from all lookup 17891\n", "50: from all lookup 1\n", "50: not from all iif eth1 lookup 1\n"} {
		if err := checkPolicyRules(other+line, false, true, lan); err == nil {
			t.Fatalf("unrejected policy conflict: %q", line)
		}
	}
}

func TestCaptureScope(t *testing.T) {
	lan := []byte(`{"up":true,"l3_device":"br-lan","ipv4-address":[
		{"address":"192.0.2.1","mask":24},{"address":"198.51.100.1","mask":24}]}`)
	for _, invalid := range []string{"192.0.2.0", "192.0.2.255", "198.51.100.1", "203.0.113.1"} {
		if _, err := parseLAN(invalid, lan); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	selected, err := parseLAN("192.0.2.28", lan)
	if err != nil {
		t.Fatal(err)
	}
	rules := captureRules(selected)
	for _, want := range []string{
		`divert iifname != "br-lan" return`,
		"divert ip saddr != 192.0.2.28 return",
		"divert ip daddr { 192.0.2.0/24, 198.51.100.0/24,",
		// nft needs an explicit protocol on the TPROXY statement itself.
		"divert meta l4proto { tcp, udp } tproxy ip to :17891",
		`dns iifname "br-lan" ip saddr 192.0.2.28 meta l4proto { tcp, udp } th dport 53`,
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("missing %q in %s", want, rules)
		}
	}
}

func TestBridgeFilters(t *testing.T) {
	const global = "proc/sys/net/bridge/bridge-nf-call-iptables"
	const local = "sys/class/net/br-lan/bridge/nf_call_iptables"
	root := fstest.MapFS{"sys/class/net/br-lan/bridge/bridge_id": {}}
	if err := checkBridgeFilters(root, "br-lan"); err != nil {
		t.Fatal("br_netfilter not loaded:", err)
	}
	for _, flags := range [][2]string{{"0", "0"}, {"0", "1"}, {"1", "0"}, {"1", "1"}} {
		root[global] = &fstest.MapFile{Data: []byte(flags[0] + "\n")}
		root[local] = &fstest.MapFile{Data: []byte(flags[1] + "\n")}
		blocked := flags[0] == "1" || flags[1] == "1"
		if err := checkBridgeFilters(root, "br-lan"); (err != nil) != blocked {
			t.Errorf("flags %v: %v", flags, err)
		}
	}
	if err := checkBridgeFilters(root, "eth0"); err != nil {
		t.Fatal("blocked non-bridge interface:", err)
	}
}

func TestCleanupRetry(t *testing.T) {
	// All network tools are test doubles. Never run the host's commands.
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("TRACE", filepath.Join(dir, "trace"))
	for name, body := range map[string]string{
		"nft": `if [ "$1" = -j ]; then
  echo '{"nftables":[{"table":{"family":"inet","name":"sailvia_mvp","comment":"sailvia-owned-v1"}}]}'
else
  read -r line
  echo "$line" >> "$TRACE"
fi`,
		"ip": `if [ "$3" = del ]; then exit 2; fi
if [ "$*" = "-4 -N -j route show table all" ]; then
  if [ "$FAIL" = route ]; then echo '[{"dst":"default","table":"17891"}]'; else echo '[]'; fi
  exit 0
fi
if [ "$2" = "$FAIL" ]; then echo remaining; fi`,
		"conntrack": `if [ "$1" = -D ]; then exit 1; fi
if [ "$FAIL" = dns ]; then echo remaining; fi`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s := service{
		statePath: filepath.Join(dir, "state.json"),
		state:     State{Enabled: true, Active: &Snapshot{Revision: 1}, Revision: 1},
		transition: func(next *Snapshot) error {
			if next != nil {
				t.Fatal("failed disable restarted capture")
			}
			return cleanupNetwork()
		},
	}
	for _, failure := range []string{"rule", "route", "dns", ""} {
		t.Setenv("FAIL", failure)
		_, err := s.handle("disable", input{Revision: s.state.Revision})
		rejected := failure != ""
		if (err != nil) != rejected || (s.lastError != nil) != rejected || s.state.Enabled {
			t.Fatalf("failure %q: err=%v last=%v enabled=%v", failure, err, s.lastError, s.state.Enabled)
		}
		trace, err := os.ReadFile(os.Getenv("TRACE"))
		flushed := strings.HasPrefix(string(trace), "flush table inet "+ownTable)
		deleted := strings.Contains(string(trace), "delete table inet "+ownTable)
		wantDeleted := failure == ""
		if err != nil || !flushed || deleted != wantDeleted {
			t.Fatalf("failure %q: ownership lost or not cleaned up: %q (%v)", failure, trace, err)
		}
	}
}

func TestDisableSaveFailure(t *testing.T) {
	s := service{
		statePath: t.TempDir(), // a directory cannot be replaced by the state file
		state:     State{Enabled: true, Active: &Snapshot{Revision: 1}, Revision: 1},
		transition: func(next *Snapshot) error {
			if next != nil {
				t.Fatal("state write failure restarted capture")
			}
			return nil
		},
	}
	if _, err := s.handle("disable", input{Revision: 1}); err == nil || s.lastError == nil {
		t.Fatal("failed state write not reported")
	}
}
