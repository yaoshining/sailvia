package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func privateTestScope() scope {
	lan := testPrivateLAN
	lan.private = &privatePlan{LAN: lan.iface, Sources: []string{lan.device + "/32"}, Peers: []string{testPrivateRule.To}}
	return lan
}

func privateSaveFixture(lan scope, chains ...legacyChain) string {
	var dump strings.Builder
	for _, c := range chains {
		fmt.Fprintf(&dump, "*%s\n:%s - [0:0]\n-A %s\n", c.table, c.name, strings.Replace(c.jump(), signature, `"`+signature+`"`, 1))
		for line := range strings.SplitSeq(c.install(lan), "\n") {
			if strings.HasPrefix(line, "-A ") {
				dump.WriteString(line + "\n")
			}
		}
		dump.WriteString("COMMIT\n")
	}
	return dump.String()
}

func TestPrivateTunnelRepairFixture(t *testing.T) {
	lan := privateTestScope()
	full := privateSaveFixture(lan, privateChains...)
	expected, err := privateFingerprints(full)
	if err != nil {
		t.Fatal(err)
	}
	guardOnly := privateSaveFixture(lan, privateGuard)
	filter := "*filter\n:FORWARD ACCEPT [0:0]\n-A FORWARD -m comment --comment \"!fw3\" -j RETURN\nCOMMIT\n"
	for _, tc := range []struct {
		name, before, after string
		want                []legacyChain
		fail                bool
	}{
		{"stock reload", filter, full, privateChains, false},
		{"one existing private chain", guardOnly, full, []legacyChain{privateSNAT, privateIngress}, false},
		{"already healthy", full, full, nil, false},
		{"foreign name", "*nat\n:SVL_PRIVATE_NAT - [0:0]\nCOMMIT\n", full, nil, true},
		{"foreign reference", "*nat\n-A PREROUTING --goto SVL_PRIVATE_NAT\nCOMMIT\n", full, nil, true},
		{"empty chain", strings.Replace(guardOnly, "-A SVL_PRIVATE "+legacyTag, "-A unrelated "+legacyTag, -1), full, nil, true},
		{"modified member", strings.Replace(guardOnly, "-j DROP", "-j RETURN", 1), full, nil, true},
		{"moved hook", strings.Replace(guardOnly, "-A FORWARD ", "-A FORWARD -j ACCEPT\n-A FORWARD ", 1), full, nil, true},
		{"second reload before verification", filter, guardOnly, privateChains, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			var actions []string
			err := repairPrivateChains(expected, func() (string, error) {
				reads++
				if reads == 1 {
					return tc.before, nil
				}
				return tc.after, nil
			}, func(chain legacyChain, test bool) error {
				actions = append(actions, fmt.Sprintf("%t:%s", test, chain.name))
				input := chain.install(lan)
				if !strings.Contains(input, "-N "+chain.name+"\n") || strings.Contains(input, "-F ") || strings.Contains(input, "-D ") {
					t.Fatalf("would replace another ruleset:\n%s", input)
				}
				return nil
			})
			if (err != nil) != tc.fail {
				t.Fatalf("unexpected result: %v", err)
			}
			var want []string
			for _, test := range []bool{true, false} {
				for _, chain := range tc.want {
					want = append(want, fmt.Sprintf("%t:%s", test, chain.name))
				}
			}
			if !slices.Equal(actions, want) {
				t.Fatalf("expected %v, got %v", want, actions)
			}
		})
	}
	for _, dryRun := range []bool{true, false} {
		var actions []string
		fault := errors.New("injected restore failure")
		err := repairPrivateChains(expected, func() (string, error) { return filter, nil }, func(chain legacyChain, test bool) error {
			actions = append(actions, fmt.Sprintf("%t:%s", test, chain.name))
			if test == dryRun && chain == privateSNAT {
				return fault
			}
			return nil
		})
		if !errors.Is(err, fault) || slices.Contains(actions, "false:"+privateIngress.name) || dryRun && slices.Contains(actions, "false:"+privateGuard.name) {
			t.Fatalf("admitted traffic after a failed restore: %v, %v", err, actions)
		}
	}
}

func TestPrivateTunnelReloadDigest(t *testing.T) {
	before := "# old time\n*filter\n:FORWARD DROP [1:32]\n-A FORWARD -j zone_lan\nCOMMIT\n"
	counters := strings.ReplaceAll(strings.ReplaceAll(before, "old time", "new time"), "1:32", "10:320")
	if privateFirewallDigest(before) != privateFirewallDigest(counters) {
		t.Fatal("counters alone would cause a spurious admin shutdown")
	}
	for _, changed := range []string{strings.ReplaceAll(before, "DROP", "ACCEPT"), strings.ReplaceAll(before, "zone_lan", "zone_guest")} {
		if privateFirewallDigest(before) == privateFirewallDigest(changed) {
			t.Fatal("failed to notice a foreign policy or rule change")
		}
	}
}

func TestPrivateTunnelRecoveryAdmission(t *testing.T) {
	for _, tc := range []struct {
		fault string
		want  string
	}{
		{"", "close repair open"},
		{"close", "close"},
		{"repair", "close repair"},
		{"open", "close repair open"},
	} {
		var actions []string
		fault := errors.New("injected failure")
		step := func(name string) func() error {
			return func() error {
				actions = append(actions, name)
				if name == tc.fault {
					return fault
				}
				return nil
			}
		}
		err := restorePrivateAdmission(step("close"), step("repair"), step("open"))
		if (tc.fault != "" && !errors.Is(err, fault)) || (tc.fault == "" && err != nil) || strings.Join(actions, " ") != tc.want {
			t.Fatalf("fault %q: %v, %v", tc.fault, actions, err)
		}
	}
}

func TestPrivateTunnelReservedResources(t *testing.T) {
	for _, tc := range []struct {
		line, table string
		conflict    bool
	}{
		{"-A OUTPUT -j MARK --set-xmark " + privateMask, "mangle", true},
		{"-A OUTPUT -j MARK --set-xmark 0x200000/0xff0000", "mangle", false},
		{"-A POSTROUTING -j CONNMARK --restore-mark", "mangle", true},
		{"-A OUTPUT -m mark --mark 0 -j RETURN", "mangle", true},
		{"-A FORWARD -j FLOWOFFLOAD", "filter", true},
		{"-A PREROUTING -j CT --zone-reply " + privateZone, "raw", true},
		{"-A OUTPUT -j CT --zone-orig mark", "raw", true},
		{"-A OUTPUT -j CT --zone-orig 12", "raw", false},
		{"-A PREROUTING -m comment --comment \"--mark 0 -j FLOWOFFLOAD\" -j RETURN", "raw", false},
	} {
		dump := "*" + tc.table + "\n" + tc.line + "\nCOMMIT\n"
		if err := legacyPrivateResources(dump, false); (err != nil) != tc.conflict {
			t.Errorf("%s: %v", tc.line, err)
		}
	}
	if err := legacyPrivateResources(privateSaveFixture(privateTestScope(), privateChains...), true); err != nil {
		t.Fatal(err)
	}
	lan := privateTestScope()
	for iface, conflict := range map[string]bool{"br-lan": true, "br-guest": false} {
		dump := "*raw\n-A PREROUTING -i " + iface + " -j CT --notrack\nCOMMIT\n"
		if err := legacyScopeConflict(dump, lan, false); (err != nil) != conflict {
			t.Errorf("unexpected raw conflict result for %s: %v", iface, err)
		}
	}
	policy := "0: from all lookup local\n500: from all fwmark 0/" + privateMark + " lookup 52\n32766: from all lookup main\n"
	if err := checkPolicyRules(policy, false, true, &lan); err == nil {
		t.Fatal("accepted a foreign RPDB rule observing the packet mark")
	}
}
