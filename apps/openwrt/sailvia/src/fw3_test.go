package main

import (
	"strings"
	"testing"
)

func TestLegacyScope(t *testing.T) {
	lan := scope{device: "192.0.2.28", iface: "br-lan", subnets: []string{"192.0.2.0/24", "198.51.100.0/24"}, ports: PortScope{TCP: "22,53,80,443", UDPBypass: "443"}}
	for _, c := range legacyChains {
		data := c.install(lan)
		if !strings.HasPrefix(data, "*"+c.table+"\n-N "+c.name+"\n") || !strings.HasSuffix(data, "-I "+c.jump()+"\nCOMMIT\n") || strings.Contains(data, "-F ") {
			t.Fatal("unsafe chain creation")
		}
		for _, line := range strings.Split(data, "\n") {
			if strings.HasPrefix(line, "-A ") && !strings.Contains(line, legacyTag) {
				t.Fatal("untagged rule")
			}
		}
		if c == guard4 || c == guard6 {
			if strings.Count(data, "--dports 17891,17892 -j DROP") != 2 || strings.Contains(data, "-j ACCEPT") {
				t.Fatal("missing TCP/UDP listener guard")
			}
		} else if !strings.Contains(data, "! -i br-lan -j RETURN") || !strings.Contains(data, "! -s 192.0.2.28/32 -j RETURN") {
			t.Fatal("unscoped capture")
		}
	}
	data := divert4.install(lan)
	for _, want := range []string{"-d 198.51.100.0/24 -j RETURN", "-p tcp -m multiport ! --dports 22,53,80,443 -j RETURN", "-p udp -m multiport --dports 443 -j RETURN", "LOCAL,BROADCAST,MULTICAST"} {
		if !strings.Contains(data, want) {
			t.Fatalf("missing %s", want)
		}
	}
	if strings.Count(data, "-j TPROXY") != 2 || strings.Count(dns4.install(lan), "--dport 53 -j REDIRECT") != 2 {
		t.Fatal("incomplete capture")
	}
	for _, p := range []string{"0", "65536", "80,", "80,80\nCOMMIT", "-1", "080", "80:90", strings.Repeat("1,", 15) + "2"} {
		if (PortScope{TCP: p}).validate() == nil || (PortScope{UDPBypass: p}).validate() == nil {
			t.Errorf("accepted %q", p)
		}
	}
}

func TestLegacyOwnership(t *testing.T) {
	c := dns4
	owned := "*nat\n:SVL_DNS - [0:0]\n-A " + c.jump() + "\n-A SVL_DNS " + legacyTag + " -j RETURN\n"
	if ok, linked, err := c.inspect(owned); !ok || !linked || err != nil {
		t.Fatal("rejected owned chain")
	}
	for _, dump := range []string{owned + "-A SVL_DNS -j DROP\n", owned + "-A PREROUTING -j SVL_DNS\n", owned + "-A " + c.jump() + "\n", "*nat\n:SVL_DNS - [0:0]\n"} {
		if _, _, err := c.inspect(dump); err == nil {
			t.Fatal("would clear foreign chain")
		}
	}
	if ok, _, err := c.inspect("*filter\n:SVL_DNS - [0:0]\n"); ok || err != nil {
		t.Fatal("looked in wrong table")
	}
}

func TestLegacyReachableConflicts(t *testing.T) {
	lan := scope{device: "192.0.2.28", iface: "br-lan", ports: PortScope{TCP: "80,443", UDPBypass: "443"}}
	for _, tc := range []struct {
		name, dump, want string
		router, owned    bool
	}{
		{"orphan PassWall chain", "*nat\n:PSW2_DNS - [0:0]\n-A PSW2_DNS -p udp --dport 53 -j REDIRECT --to-ports 1053\nCOMMIT", "", false, false},
		{"matching nested netfilter DNS", "*nat\n-A PREROUTING -i br-lan -j dispatch\n-A dispatch -s 192.0.2.0/24 -g PSW2_DNS\n-A PSW2_DNS -p udp --dport 53 -j REDIRECT --to-ports 1053\nCOMMIT", "nat/PREROUTING → PSW2_DNS：REDIRECT", false, false},
		{"another client", "*nat\n-A PREROUTING -i br-lan -s 192.0.2.29/32 -j OTHER\n-A OTHER -j REDIRECT\nCOMMIT", "", false, false},
		{"negated interface", "*mangle\n-A PREROUTING ! -i br-lan -j CHILD\n-A CHILD -j TPROXY\nCOMMIT", "", false, false},
		{"wildcard interface", "*mangle\n-A PREROUTING -i br-+ -p tcp --dport 80 -j TPROXY\nCOMMIT", "TPROXY", false, false},
		{"disjoint port", "*mangle\n-A PREROUTING -p udp -m multiport --dports 443,443 -j OTHER\n-A OTHER -j TPROXY\nCOMMIT", "", false, false},
		{"disjoint nested port", "*mangle\n-A PREROUTING -p tcp --dport 80 -j OTHER\n-A OTHER -p tcp --dport 443 -j TPROXY\nCOMMIT", "", false, false},
		{"port forward is not DNS", "*nat\n-A PREROUTING -p tcp --dport 80 -j DNAT --to-destination 192.0.2.22\nCOMMIT", "", false, false},
		{"ordinary firewall comments", "*nat\n-A PREROUTING -m comment --comment \"PSW2_DNS -j REDIRECT\" -j ACCEPT\nCOMMIT", "", false, false},
		{"not activated in this scope", "*mangle\n-A OUTPUT -j TPROXY\nCOMMIT", "", false, false},
		{"router capture", "*nat\n-A OUTPUT -p tcp --dport 443 -j REDIRECT\nCOMMIT", "nat/OUTPUT", true, false},
		{"router DNS excluded", "*nat\n-A OUTPUT -p udp --dport 53 -j REDIRECT\nCOMMIT", "", true, false},
		{"own chain", "*nat\n-A PREROUTING -j SVL_DNS\n-A SVL_DNS -j REDIRECT\nCOMMIT", "", false, true},
		{"reserved mark", "*mangle\n-A PREROUTING -j MARK --set-xmark 0/0x40000000\nCOMMIT", "MARK", false, false},
		{"unrelated mark", "*mangle\n-A PREROUTING -j MARK --set-xmark 0/0xff\nCOMMIT", "", false, false},
		{"reverse flow offload", "*filter\n-A FORWARD -o br-lan -d 192.0.2.28/32 -j FLOWOFFLOAD\nCOMMIT", "FLOWOFFLOAD", false, false},
		{"goto follows references", "*mangle\n-A PREROUTING --goto HOOK\n-A HOOK -j TPROXY\nCOMMIT", "TPROXY", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := lan
			cfg.router = tc.router
			err := legacyScopeConflict(tc.dump, cfg, tc.owned)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}
