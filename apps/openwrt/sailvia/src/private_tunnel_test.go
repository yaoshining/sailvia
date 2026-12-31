package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var testPrivateLAN = scope{device: "192.168.100.137", iface: "br-lan"}
var testPrivateRule = privateRule{"br-lan", "192.168.3.0/24", "100.80.20.5/32"}

func TestPrivateTunnelDiscovery(t *testing.T) {
	lan := testPrivateLAN
	main := []privateRoute{
		{Destination: "192.168.100.0/24", Device: lan.iface, Scope: "link"},
		{Destination: "192.168.3.0/24", Device: lan.iface, Gateway: lan.device},
		{Destination: "192.168.4.0/24", Device: lan.iface, Gateway: "192.168.100.138"},
		{Destination: "default", Device: lan.iface, Gateway: lan.device},
	}
	tail := []privateRoute{{Destination: "100.64.0.0/10", Device: tailscaleDevice}, {Destination: "default", Device: tailscaleDevice}}
	data := []byte(`{"Self":{"TailscaleIPs":["100.80.20.1"]},"Peer":{"node":{"TailscaleIPs":["100.80.20.5","fd7a::5","1.1.1.1"]}}}`)
	peers, err := tailscalePeers(data)
	if err != nil {
		t.Fatal(err)
	}
	p, err := discoverPrivatePlan(lan, true, main, nil, tail, peers, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Sources, []string{"192.168.100.137/32", "192.168.3.0/24"}) || !slices.Equal(p.Peers, []string{testPrivateRule.To}) {
		t.Fatalf("unexpected plan: %+v", p)
	}
	for _, tc := range []struct {
		router bool
		routes []privateRoute
	}{{false, main}, {true, main[:1]}} {
		q, err := discoverPrivatePlan(lan, tc.router, tc.routes, nil, tail, peers, nil)
		if err != nil || len(q.Sources) != 1 {
			t.Fatalf("ordinary or NAT scope expanded: %+v %v", q, err)
		}
	}
	if _, err := discoverPrivatePlan(lan, true, main, nil, tail[1:], peers, nil); err == nil {
		t.Fatal("exit route alone cannot qualify")
	}
	if q, err := discoverPrivatePlan(lan, true, main, nil, nil, nil, p); err != nil || !samePrivatePlan(p, q) {
		t.Fatalf("lost withdrawn peer: %+v %v", q, err)
	}
	if _, err := discoverPrivatePlan(lan, true, main, []privateRoute{{Destination: "100.80.20.5", Type: "local"}}, tail, peers, nil); err == nil {
		t.Fatal("accepted an IP owned by the router")
	}
	if _, err := discoverPrivatePlan(lan, true, main, nil, append(tail, privateRoute{Destination: "100.80.20.5", Device: "wan"}), peers, nil); err == nil {
		t.Fatal("accepted a peer routed out the wrong interface")
	}
	if _, err := discoverPrivatePlan(lan, true, append(main, privateRoute{Destination: "192.168.3.0/24", Device: "br-other", Scope: "link"}), nil, tail, peers, nil); err == nil {
		t.Fatal("accepted overlapping delegated scope")
	}
}

func TestPrivateTunnelNexthopConflicts(t *testing.T) {
	const mainJSON = `[
		{"dst":"192.168.100.0/24","dev":"br-lan","scope":"link"},
		{"dst":"192.168.3.0/24","gateway":"192.168.100.137","dev":"br-lan"},
		{"dst":"192.168.4.0/24","gateway":"192.168.100.137","dev":"br-lan","nhid":42}
	]`
	var main []privateRoute
	if err := json.Unmarshal([]byte(mainJSON), &main); err != nil {
		t.Fatal(err)
	}
	peer := []string{"100.80.20.5"}
	tail := []privateRoute{{Destination: "100.64.0.0/10", Device: tailscaleDevice}}
	p, err := discoverPrivatePlan(testPrivateLAN, true, main, nil, tail, peer, nil)
	if err != nil || !slices.Equal(p.Sources, []string{"192.168.100.137/32", "192.168.3.0/24"}) {
		t.Fatalf("accepted an indirect nexthop or lost a direct one: %+v %v", p, err)
	}
	for _, row := range []string{
		`{"dst":"192.168.3.128/25","nexthops":[{"gateway":"192.168.100.138","dev":"br-lan"},{"gateway":"192.168.100.137","dev":"br-lan"}]}`,
		`{"dst":"192.168.3.128/25","gateway":"192.168.100.137","dev":"br-lan","nhid":42}`,
		`{"dst":"192.168.3.128/25","type":"blackhole"}`,
	} {
		var r privateRoute
		if err := json.Unmarshal([]byte(row), &r); err != nil {
			t.Fatal(err)
		}
		if _, err := discoverPrivatePlan(testPrivateLAN, true, append(slices.Clone(main), r), nil, tail, peer, nil); err == nil {
			t.Errorf("accepted a conflicting delegated route: %s", row)
		}
	}
	for _, r := range []privateRoute{
		{Destination: testPrivateRule.To, Device: tailscaleDevice, Nexthops: json.RawMessage(`[{"dev":"wan"}]`)},
		{Destination: testPrivateRule.To, Device: tailscaleDevice, NexthopID: json.RawMessage(`42`)},
		{Destination: testPrivateRule.To, Device: tailscaleDevice, Gateway: "100.80.20.2"},
		{Destination: testPrivateRule.To, Device: tailscaleDevice, Via: json.RawMessage(`{"family":"inet6","host":"fe80::1"}`)},
	} {
		if _, err := discoverPrivatePlan(testPrivateLAN, true, main, nil, append(slices.Clone(tail), r), peer, nil); err == nil {
			t.Errorf("accepted a conflicting tailnet route: %+v", r)
		}
	}
}

func TestPrivateTunnelPreviewToken(t *testing.T) {
	settings := Settings{Device: testPrivateLAN.device, Tailscale: true, Default: "direct"}
	plan := &privatePlan{LAN: testPrivateLAN.iface, Sources: []string{testPrivateLAN.device + "/32"}, Peers: []string{testPrivateRule.To}}
	s := &service{statePath: filepath.Join(t.TempDir(), "state.json"), state: State{Revision: 4}}
	var transitioned int
	s.transition = func(snapshot *Snapshot) error {
		transitioned++
		if !samePrivatePlan(snapshot.Private, plan) {
			t.Fatalf("transition did not receive the confirmed plan: %+v", snapshot.Private)
		}
		return nil
	}
	// A second preview can replace the first without changing the state revision.
	s.privatePreview = &privatePreview{snapshot: &Snapshot{Revision: 5, Settings: settings, Private: plan}, token: "current-preview"}
	for _, token := range []string{"", "superseded-preview"} {
		if _, err := s.handle("apply", input{Revision: 4, Settings: settings, Token: token}); err == nil {
			t.Fatalf("accepted missing or superseded confirmation: %q", token)
		}
	}
	changed := settings
	changed.Downstream = true
	if _, err := s.handle("apply", input{Revision: 4, Settings: changed, Token: "current-preview"}); err == nil || transitioned != 0 {
		t.Fatal("accepted a change to the previewed source scope")
	}
	if _, err := s.handle("apply", input{Revision: 4, Settings: settings, Token: "current-preview"}); err != nil || transitioned != 1 {
		t.Fatalf("current confirmation was not applied exactly once: %v", err)
	}
	if _, err := s.handle("apply", input{Revision: 5, Settings: settings, Token: "current-preview"}); err == nil || transitioned != 1 {
		t.Fatal("accepted replay of a used confirmation")
	}
}

func TestPrivateTunnelPolicyOwnership(t *testing.T) {
	const lookup = "101: from 192.168.3.0/24 to 100.80.20.5 fwmark " + privateMask + " iif br-lan lookup 52 suppress_prefixlength 9"
	const block = "102: from 192.168.3.0/24 to 100.80.20.5 iif br-lan unreachable"
	const other = "5270: from all lookup 52"
	r := testPrivateRule
	if got := strings.Join(r.args(privateBlock), " "); got != "pref 102 from 192.168.3.0/24 to 100.80.20.5/32 iif br-lan unreachable" {
		t.Fatal(got)
	}
	remaining, seen, err := privatePolicyRules(strings.Join([]string{lookup, block, other}, "\n"), []privateRule{r})
	if err != nil || remaining != other || !seen[privateRuleKey{rule: r, pref: privateLookup}] || !seen[privateRuleKey{rule: r, pref: privateBlock}] {
		t.Fatalf("unexpected policy parse: %q, %v, %v", remaining, seen, err)
	}
	if _, _, err := privatePolicyRules(lookup, nil); err == nil {
		t.Fatal("adopted unowned rule")
	}
	old := strings.Replace(lookup, " fwmark "+privateMask, "", 1)
	if _, keys, err := privatePolicyRules(old, []privateRule{r}); err != nil || !keys[privateRuleKey{rule: r, pref: privateLookup, unmarked: true}] {
		t.Fatal("cannot identify the previous trial rule for cleanup")
	}
	for _, changed := range []string{strings.Replace(block, "br-lan", "br-guest", 1), lookup + "\n" + lookup, lookup + "\n" + old, strings.Replace(lookup, "length 9", "length 0", 1), strings.Replace(lookup, privateMask, "0x10000000/0x30000000", 1)} {
		if _, _, err := privatePolicyRules(changed, []privateRule{r}); err == nil {
			t.Errorf("accepted changed rule: %s", changed)
		}
	}
}

func TestPrivateTunnelLegacyRules(t *testing.T) {
	lan := testPrivateLAN
	lan.private = &privatePlan{LAN: lan.iface, Sources: []string{lan.device + "/32", testPrivateRule.From}, Peers: []string{testPrivateRule.To}}
	for _, c := range []legacyChain{divert4, dns4} {
		rules := c.install(lan)
		if !strings.Contains(rules, "-d 100.80.20.5/32 -j RETURN") || strings.Contains(rules, testPrivateRule.From) {
			t.Fatalf("private path leaked into proxy or DNS scope:\n%s", rules)
		}
	}
	for _, src := range lan.private.Sources {
		if got := privateGuard.install(lan); !strings.Contains(got, "-i br-lan -s "+src+" -d 100.80.20.5/32 ! -o tailscale0 -j DROP") || strings.Contains(got, "-j ACCEPT") {
			t.Fatalf("unsafe guard rules:\n%s", got)
		}
		if got := privateSNAT.install(lan); !strings.Contains(got, "-s "+src+" -d 100.80.20.5/32 -o tailscale0 -m mark --mark "+privateMask+" -m conntrack --ctdir ORIGINAL -j MASQUERADE") {
			t.Fatalf("missing scoped SNAT:\n%s", got)
		}
		match := "-i br-lan -s " + src + " -d 100.80.20.5/32 -j "
		classifier := privateIngress.install(lan)
		zone := strings.Index(classifier, match+"CT --zone-orig "+privateZone)
		marked := strings.Index(classifier, match+"MARK --set-xmark "+privateMask)
		if zone < 0 || marked <= zone || strings.Contains(classifier, "--zone-reply") || strings.Contains(classifier, "-j CONNMARK") {
			t.Fatalf("unsafe ingress classifier:\n%s", classifier)
		}
	}
	competing := "*mangle\n-A PREROUTING -i br-lan -s 192.168.3.5/32 -p tcp -j TPROXY\nCOMMIT\n"
	if err := legacyScopeConflict(competing, lan, false); err == nil {
		t.Fatal("missed conflict on delegated scope")
	}
}

// Run only in a fresh isolated Linux network namespace with CAP_NET_ADMIN.
func TestPrivateTunnelKernelPolicy(t *testing.T) {
	if os.Getenv("SAILVIA_TEST_PRIVATE_NETNS") != "1" {
		t.Skip("requires a disposable Linux network namespace")
	}
	ip := func(args ...string) string {
		t.Helper()
		out, err := command("", "ip", args...)
		if err != nil {
			t.Fatalf("ip %v: %v (%s)", args, err, out)
		}
		return string(out)
	}
	if out := ip("-o", "link", "show", "up"); strings.TrimSpace(out) != "" &&
		(strings.Count(strings.TrimSpace(out), "\n") != 0 || !strings.HasPrefix(out, "1: lo:")) {
		t.Fatal("refusing to change a namespace with active non-loopback interfaces")
	}
	if out := ip("-4", "route", "show", "table", "main"); strings.TrimSpace(out) != "" {
		t.Fatal("namespace has existing IPv4 routes")
	}
	for _, iface := range []string{"br-lan", "tailscale0", "wan-test"} {
		ip("link", "add", iface, "type", "bridge")
		ip("link", "set", "dev", iface, "up")
	}
	ip("addr", "add", "192.168.100.1/24", "dev", "br-lan")
	ip("route", "add", "192.168.3.0/24", "via", "192.168.100.137", "dev", "br-lan")
	ip("route", "add", "default", "dev", "wan-test")
	ip("route", "add", "100.64.0.0/10", "dev", "tailscale0", "table", "52")
	ip("route", "add", "default", "dev", "tailscale0", "table", "52")
	ip("route", "add", "100.0.0.0/9", "dev", "tailscale0", "table", "52")
	ip("rule", "add", "pref", "6000", "iif", "wan-test", "lookup", "main")
	originalPolicy := ip("-4", "rule", "show")
	main, err := readIPv4Routes("main")
	if err != nil {
		t.Fatal(err)
	}
	all, err := readIPv4Routes("all")
	if err != nil {
		t.Fatal(err)
	}
	var tail []privateRoute
	for _, r := range all {
		if string(r.Table) == `"52"` || string(r.Table) == "52" {
			tail = append(tail, r)
		}
	}
	p, err := discoverPrivatePlan(testPrivateLAN, true, main, nil, tail, []string{"100.80.20.5", "100.80.20.6"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sources) != 2 {
		t.Fatalf("did not read real downstream route: %+v", p)
	}
	rules, err := p.rules()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "policy.json")
	if err := stagePrivatePolicy(marker, rules); err != nil {
		t.Fatal(err)
	}
	if err := stagePrivatePolicy(marker, rules); err != nil {
		t.Fatalf("reapply not idempotent: %v", err)
	}
	get := func(src, dst string, marked bool) []string {
		args := []string{"-4", "route", "get", dst, "from", src, "iif", "br-lan"}
		if marked {
			args = append(args, "mark", privateMark)
		}
		return args
	}
	assertBlocked := func(marked bool) {
		t.Helper()
		if out, err := command("", "ip", get("192.168.3.12", "100.80.20.5", marked)...); err == nil {
			t.Fatalf("private route was not blocked (mark=%v): %s", marked, out)
		}
	}
	assertBlocked(true)
	old := privateRuleKey{rule: rules[0], pref: privateLookup, unmarked: true}
	if err := old.change("add"); err != nil {
		t.Fatal(err)
	}
	if err := openPrivatePolicy(marker, rules); err == nil {
		t.Fatal("enabled a lookup before the old trial lookup was removed")
	}
	if err := closePrivatePolicy(marker); err != nil {
		t.Fatal(err)
	}
	if err := openPrivatePolicy(marker, rules); err != nil {
		t.Fatal(err)
	}
	if err := openPrivatePolicy(marker, rules); err != nil {
		t.Fatalf("reopening is not idempotent: %v", err)
	}
	assertBlocked(false)
	for _, tc := range []struct{ src, dst, dev string }{
		{"192.168.3.12", "100.80.20.5", "tailscale0"}, {"192.168.3.12", "100.80.20.6", "tailscale0"},
		{"192.168.100.137", "100.80.20.5", "tailscale0"}, {"192.168.100.11", "100.80.20.5", "wan-test"},
		{"192.168.3.12", "8.8.8.8", "wan-test"}, {"192.168.3.12", "100.86.20.1", "wan-test"},
	} {
		if !slices.Contains(strings.Fields(ip(get(tc.src, tc.dst, true)...)), tc.dev) {
			t.Fatalf("wrong route for %+v", tc)
		}
	}
	ip("route", "del", "100.64.0.0/10", "dev", "tailscale0", "table", "52")
	assertBlocked(true)
	assertBlocked(false)
	// Shrink the plan without clearing rules for retained addresses.
	if err := finishPrivatePolicy(marker, []privateRule{testPrivateRule}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(ip(get("192.168.3.12", "100.80.20.6", true)...)), "wan-test") {
		t.Fatal("obsolete path was not removed")
	}
	assertBlocked(true)
	if err := removePrivatePolicy(marker); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(ip(get("192.168.3.12", "100.80.20.5", false)...)), "wan-test") {
		t.Fatal("cleanup did not restore original route")
	}
	if ip("-4", "rule", "show") != originalPolicy {
		t.Fatal("cleanup changed unrelated IPv4 policy rules")
	}
}
