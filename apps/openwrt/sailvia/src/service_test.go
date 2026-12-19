package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func subscriptionFixture(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile("../../../../shared/fixtures/openwrt-subscription.yaml")
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := parseNodes(data)
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

func TestSubscriptionIsolatesLocalConfig(t *testing.T) {
	nodes := subscriptionFixture(t)
	if got := nodeNames(nodes); !reflect.DeepEqual(got, []string{"Test HTTP", "Test SOCKS"}) {
		t.Fatal(got)
	}
	if _, leaked := nodes[0]["dialer-proxy"]; leaked {
		t.Fatal("unmanaged routing setting leaked through subscription")
	}
	for _, invalid := range []string{
		"proxies: [&p {name: Demo, type: http, server: example.org, port: 9}, *p]",
		"proxies: [{name: DIRECT, type: http, server: example.org, port: 8080}]",
		"proxies: [{name: A, name: B, type: http, server: example.org, port: 9}]",
		"proxies: [not-a-node]",
	} {
		if _, err := parseNodes([]byte(invalid)); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestSubscriptionStateRoundTrip(t *testing.T) {
	nodes, err := parseNodes([]byte("proxies: [{name: Numeric, type: http, server: proxy.test, port: 443, password: 9007199254740993}]"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	s := service{statePath: filepath.Join(dir, "state.json")}
	if err := s.save(State{Subscription: Subscription{Nodes: nodes}}); err != nil {
		t.Fatal(err)
	}
	state, err := readState(s.statePath)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := buildConfig(Settings{Default: "proxy", Selected: "Numeric"}, state.Subscription.Nodes, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	proxies, err := json.Marshal(cfg["proxies"])
	if err != nil || !strings.Contains(string(proxies), `"password":9007199254740993`) {
		t.Fatal("integer field lost precision after restoring state")
	}
	if err := os.WriteFile(s.statePath, []byte("{} {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readState(s.statePath); err == nil {
		t.Fatal("accepted multiple state objects")
	}
}

func TestRefreshFailureKeepsSubscription(t *testing.T) {
	s := service{
		statePath: filepath.Join(t.TempDir(), "state.json"),
		state: State{Revision: 7, Subscription: Subscription{
			URL:   "https://127.0.0.1/private?token=hidden-fixture",
			Nodes: subscriptionFixture(t),
		}},
	}
	_, err := s.handle("refresh", input{Revision: 7})
	if err == nil || s.lastError == nil || s.state.Revision != 7 ||
		len(s.state.Subscription.Nodes) != 2 || strings.Contains(err.Error(), "hidden-fixture") {
		t.Fatalf("refresh did not preserve and redact the subscription: %v", err)
	}
}

func TestSubscriptionRequiresConfirmation(t *testing.T) {
	s := service{statePath: filepath.Join(t.TempDir(), "state.json")}
	nodes := subscriptionFixture(t)
	view, err := s.stageSubscription(Subscription{URL: "https://example.org/feed?token=fixture", Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview changed stored subscription: %v", err)
	}
	if _, err := s.handle("import", input{Token: "wrong"}); err == nil {
		t.Fatal("accepted wrong confirmation")
	}
	if _, err := s.handle("import", input{Token: view["token"].(string)}); err != nil {
		t.Fatal(err)
	}
	state, err := readState(s.statePath)
	if err != nil || len(state.Subscription.Nodes) != 2 || s.pending != nil {
		t.Fatalf("confirmation not persisted: %v", err)
	}
}

func TestSaveNodeWhileDisabled(t *testing.T) {
	s := service{
		state:     State{Subscription: Subscription{Nodes: subscriptionFixture(t)}},
		statePath: filepath.Join(t.TempDir(), "state.json"),
	}
	if _, err := s.handle("select", input{Node: "Test HTTP"}); err != nil {
		t.Fatal(err)
	}
	restored, err := readState(s.statePath)
	if err != nil || restored.PreferredNode != "Test HTTP" || restored.Active != nil || restored.Enabled {
		t.Fatalf("selection did not persist independently of capture: %v", err)
	}
}

func TestSelectionLostResponse(t *testing.T) {
	// The old snapshot must remain authoritative even if Mihomo changed
	// the selector before the reply was lost.
	dir, err := os.MkdirTemp("/tmp", "sv-selector-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "core.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan string, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var change struct{ Name string }
		if r.URL.Path != "/proxies/"+group || r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&change) != nil {
			t.Error("unexpected selector request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- change.Name
		if change.Name == "Test SOCKS" {
			// Drop the response after handling the change, not before.
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go srv.Serve(listener)
	defer srv.Close()
	old := &Snapshot{Revision: 5, Settings: Settings{Default: "proxy", Selected: "Test HTTP"}, Nodes: subscriptionFixture(t)}
	s := service{state: State{Revision: 5, Active: old, Enabled: true, PreferredNode: old.Settings.Selected},
		active: &engine{}, coreSocket: socket, statePath: filepath.Join(dir, "state.json"),
		transition: func(*Snapshot) error {
			t.Fatal("successful selector compensation should not restart capture")
			return nil
		}}
	if _, err := s.handle("select", input{Revision: 5, Node: "Test SOCKS"}); err == nil {
		t.Fatal("reported success despite losing the response")
	}
	if len(requests) != 2 || <-requests != "Test SOCKS" || <-requests != "Test HTTP" {
		t.Fatal("did not restore the previous runtime selection")
	}
	if s.state.Active != old || s.state.PreferredNode != "Test HTTP" || s.state.Revision != 5 {
		t.Fatal("unconfirmed selector change altered the stored snapshot")
	}
	if _, err := os.Stat(s.statePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected state file after selector failure")
	}
}

func TestOrderAndGeoValidation(t *testing.T) {
	s := Settings{Default: "direct", Selected: "Test SOCKS", Rules: []Rule{
		{Kind: "SRC-IP-CIDR", Value: "192.0.2.28", Exit: "direct", Enabled: true},
		{Kind: "DOMAIN-SUFFIX", Value: "example.org", Exit: "proxy", Enabled: true},
		{Kind: "GEOIP", Value: "unused", Exit: "proxy", Enabled: false},
	}}
	dir := t.TempDir()
	cfg, err := buildConfig(s, subscriptionFixture(t), dir, filepath.Join(dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"SRC-IP-CIDR,192.0.2.28/32,DIRECT", "DOMAIN-SUFFIX,example.org," + group, "MATCH,DIRECT"}
	if !reflect.DeepEqual(cfg["rules"], want) {
		t.Fatalf("got %v", cfg["rules"])
	}
	s.Rules[0], s.Rules[1] = s.Rules[1], s.Rules[0]
	cfg, err = buildConfig(s, subscriptionFixture(t), dir, filepath.Join(dir, "core.sock"))
	if got := cfg["rules"].([]string)[0]; err != nil || got != want[1] {
		t.Fatalf("%v, %v", got, err)
	}
	s.Rules[2].Enabled = true
	if _, err := buildConfig(s, subscriptionFixture(t), dir, ""); err == nil || !strings.Contains(err.Error(), "3") {
		t.Fatalf("expected the missing Geo rule to be identified: %v", err)
	}
	s.Rules = []Rule{{Kind: "DOMAIN", Value: "example.org,DIRECT", Exit: "proxy", Enabled: true}}
	if _, err := buildConfig(s, subscriptionFixture(t), dir, ""); err == nil {
		t.Fatal("accepted rule injection")
	}
}

func TestRuntimeConnectionTruth(t *testing.T) {
	var row coreConnection
	const data = `{"id":"test","metadata":{"type":"TProxy","sourceIP":"192.0.2.28","host":"example.org","destinationPort":"443"},"rule":"DomainSuffix","rulePayload":"example.org","chains":["A","Sailvia Proxy"],"download":0}`
	if err := json.Unmarshal([]byte(data), &row); err != nil {
		t.Fatal(err)
	}
	nodes := []string{"A", "B"}
	path, ok := explain(row, "192.0.2.28", nodes)
	if !ok || path.Exit != "A" || path.PolicyGroup != group || path.RuleValue != "example.org" ||
		path.Download == nil || *path.Download != 0 || path.Upload != nil {
		t.Fatalf("unexpected runtime path: %+v", path)
	}
	row.Chains = []string{group}
	path, ok = explain(row, "192.0.2.28", nodes)
	if !ok || path.ExitKind != "unknown" || path.Exit != "" || path.PolicyGroup != group {
		t.Fatalf("%+v", path)
	}
	row.Chains = []string{"DIRECT"}
	path, ok = explain(row, "192.0.2.28", nodes)
	if !ok || path.ExitKind != "direct" || path.PolicyGroup != "" {
		t.Fatalf("%+v", path)
	}
	if _, ok := explain(row, "192.0.2.29", nodes); ok {
		t.Fatal("classified an unmanaged device")
	}
	row.Metadata.Type = "HTTP"
	if _, ok := explain(row, "192.0.2.28", nodes); ok {
		t.Fatal("classified a non-transparent inbound")
	}
}

func TestApplyRollback(t *testing.T) {
	for _, old := range []*Snapshot{nil, {Revision: 3}} {
		dir := t.TempDir()
		s := service{state: State{Active: old, Enabled: old != nil, Revision: 3}, statePath: filepath.Join(dir, "state.json")}
		candidate := &Snapshot{Revision: 4}
		var attempted []*Snapshot
		s.transition = func(snapshot *Snapshot) error {
			attempted = append(attempted, snapshot)
			if snapshot == candidate {
				return errors.New("injected startup failure")
			}
			return nil
		}
		err := s.apply(State{Active: candidate, Previous: old, Enabled: true, Revision: 4})
		if err == nil || len(attempted) != 2 || attempted[0] != candidate || attempted[1] != old ||
			s.state.Active != old || s.state.Enabled != (old != nil) {
			t.Fatalf("state=%+v attempts=%+v err=%v", s.state, attempted, err)
		}
	}
}

func TestMihomoValidation(t *testing.T) {
	binary := os.Getenv("TEST_MIHOMO")
	if binary == "" {
		t.Skip("set TEST_MIHOMO to exercise the pinned local core")
	}
	dir := t.TempDir()
	s := service{binary: binary, dir: dir, statePath: filepath.Join(dir, "state.json"), coreSocket: filepath.Join(dir, "core.sock")}
	settings := Settings{Selected: "Test HTTP", Default: "proxy", Rules: []Rule{{Kind: "DOMAIN-SUFFIX", Value: "example.org", Exit: "direct", Enabled: true}}}
	if _, err := s.validate(&Snapshot{Settings: settings, Nodes: subscriptionFixture(t)}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), []byte("bad-data"), 0600); err != nil {
		t.Fatal(err)
	}
	settings.Rules = []Rule{{Kind: "GEOSITE", Value: "nonexistent", Exit: "direct", Enabled: true}}
	if _, err := s.validate(&Snapshot{Settings: settings, Nodes: subscriptionFixture(t)}); err == nil || !strings.Contains(err.Error(), "1") {
		t.Fatalf("Mihomo failed to reject invalid Geo data at the rule: %v", err)
	}
}

func TestNftSyntax(t *testing.T) {
	if os.Getenv("TEST_SAILVIA_NFT") != "1" {
		t.Skip("requires an isolated network namespace with NET_ADMIN")
	}
	rules := guardRules() + captureRules(scope{device: "192.0.2.28", iface: "sailvia-test", ports: PortScope{TCP: "80,443", UDPBypass: "443"}, subnets: []string{"192.0.2.0/24", "198.51.100.0/24"}, router: true})
	if err := nftApply(rules, true); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Logf("nft: %s", exit.Stderr)
		}
		t.Fatalf("nft rule validation: %v", err)
	}
}

func TestVisualPreviewRejectsCaptureEvenWithSavedState(t *testing.T) {
	mode := buildMode
	buildMode = "visual-preview"
	t.Cleanup(func() { buildMode = mode })
	s := service{
		state: State{Active: &Snapshot{Revision: 1}, Enabled: true},
		transition: func(*Snapshot) error {
			t.Fatal("preview invoked a network transition")
			return nil
		},
	}
	status := s.getStatus(true)
	if status.CaptureAvailable || status.Enabled || status.Running {
		t.Fatalf("preview reports capture: %+v", status)
	}
	for _, op := range []string{"apply", "disable", "rollback"} {
		if _, err := s.handle(op, input{}); err == nil || err.Error() != previewOnlyMessage {
			t.Fatalf("%s did not return the preview lock: %v", op, err)
		}
	}
	if err := s.stopRuntime(); err != nil {
		t.Fatal(err)
	}
}
