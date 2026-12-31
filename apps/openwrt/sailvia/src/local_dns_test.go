package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"sailvia/internal/localdns"
)

func localDNSHTTP[T any](t *testing.T, s *service, method string, payload any, wantError string) T {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/"+method, strings.NewReader(string(body)))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	var reply struct {
		OK    bool   `json:"ok"`
		Data  T      `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.OK != (wantError == "") || (wantError != "" && !strings.Contains(reply.Error, wantError)) {
		t.Fatalf("%s response = %s, expected error containing %q", method, w.Body.String(), wantError)
	}
	return reply.Data
}

func localDNSChangeBody(revision uint64, enabled bool, records ...localdns.Record) map[string]any {
	return map[string]any{"change": map[string]any{"revision": revision, "enabled": enabled, "records": append([]localdns.Record{}, records...)},
		"ubus_rpc_session": "fixture-parameter-not-an-authorization-check"}
}

func localDNSImportBody(revision uint64, text string) map[string]any {
	return map[string]any{"migration": map[string]any{"revision": revision, "text": text}}
}

func localDNSCheckBody(name, kind, transport string) map[string]any {
	return map[string]any{"check": localDNSCheck{Name: name, Kind: kind, Transport: transport}}
}

func localDNSPorts(t *testing.T) [2]uint16 {
	t.Helper()
	var ports [2]uint16
	for i := range ports {
		for {
			tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			p := tcp.Addr().(*net.TCPAddr).Port
			udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p})
			if err != nil {
				_ = tcp.Close()
				continue
			}
			defer tcp.Close()
			defer udp.Close()
			ports[i] = uint16(p)
			break
		}
	}
	return ports
}

func TestLocalDNSDefaultAndAuthorizationContract(t *testing.T) {
	// HTTP fixture tests the application envelope, not the rpcd session ACL.
	// The daemon's real socket remains mode 0600; no daemon is started here.
	stateDir, runDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &service{dir: runDir}
	s.startLocalDNS(ctx, stateDir)
	defer s.localDNS.close()
	view := localDNSHTTP[localDNSView](t, s, "localDNSList", map[string]any{}, "")
	if view.Revision != 0 || !view.Available || view.Enabled || view.Running || len(view.Records) != 0 {
		t.Fatalf("not default-off: %+v", view)
	}
	if _, err := os.Stat(filepath.Join(stateDir, localDNSStore)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("default-off touched durable state: %v", err)
	}
	noopProbe := localDNSHTTP[localdns.ProbeResult](t, s, "localDNSProbe", localDNSCheckBody("test.lab.test", "A", "udp"), "")
	if noopProbe.Code != "REFUSED" {
		t.Fatalf("disabled resolver did not refuse: %+v", noopProbe)
	}
	for _, payload := range []any{
		map[string]any{"path": "/etc/config/dhcp"},
		map[string]any{"change": map[string]any{"revision": 0, "enabled": true, "records": []int{}, "executable": "not allowed"}},
	} {
		localDNSHTTP[any](t, s, "localDNSApply", payload, "请求格式无效")
	}
	localDNSHTTP[any](t, s, "localDNSApply", map[string]any{"change": map[string]any{"enabled": true}}, "缺少")
	localDNSHTTP[any](t, s, "localDNSProbe", localDNSCheckBody("locK.lab.test", "A", "tcp"), "请输入")
	localDNSHTTP[any](t, s, "localDNSProbe", localDNSCheckBody("test.lab.test", "ANY", "tcp"), "请输入")
	localDNSHTTP[any](t, s, "localDNSList", localDNSCheckBody("test.lab.test", "A", "tcp"), "格式无效")

	t.Run("preview locked", func(t *testing.T) {
		original := buildMode
		buildMode = "visual-preview"
		defer func() { buildMode = original }()
		dir := t.TempDir()
		locked := &service{dir: dir}
		locked.startLocalDNS(ctx, stateDir)
		if locked.localDNS != nil {
			t.Fatal("preview initialized local DNS")
		}
		for _, m := range []string{"localDNSList", "localDNSApply", "localDNSProbe", "localDNSImportPreview", "localDNSReplay"} {
			localDNSHTTP[any](t, locked, m, map[string]any{}, "锁定")
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatalf("preview accessed the resolver runtime: %v %v", files, err)
		}
	})
}

func TestLocalDNSImportAndPolicyIsSeparate(t *testing.T) {
	opts := localDNSOptions(t.TempDir(), t.TempDir())
	opts.Dnsmasq = "/not-a-real-fixture-binary"
	d := &DNSSettings{Remote: "https://doh.lab.test/dns-query", Hosts: []string{"static.lab.test=192.168.1.2"},
		NodeResolvers: []NodeDNSPolicy{{Match: "+.nodes.lab.test"}}}
	s := &service{localDNS: newLocalDNS(opts), state: State{Revision: 7,
		Active:       &Snapshot{Settings: Settings{DNS: d, Default: "direct"}},
		Subscription: Subscription{Nodes: []map[string]any{{"server": "proxy.lab.test"}}},
	}}
	defer s.localDNS.close()
	start := localDNSHTTP[status](t, s, "status", nil, "")
	for _, reserved := range []string{"static.lab.test", "doh.lab.test", "nodes.lab.test", "child.nodes.lab.test", "proxy.lab.test"} {
		localDNSHTTP[any](t, s, "localDNSImportPreview", localDNSImportBody(0, reserved+"=192.168.1.8"), "冲突")
		localDNSHTTP[any](t, s, "localDNSApply", localDNSChangeBody(0, true, localdns.Record{Name: reserved, IPv4: "192.168.1.8", Enabled: true}), "冲突")
	}
	localDNSHTTP[any](t, s, "localDNSImportPreview", localDNSImportBody(0, "/etc/config/dhcp"), "域名=IPv4")
	localDNSHTTP[any](t, s, "localDNSImportPreview", localDNSImportBody(0, "a.lab.test=192.168.1.1\nA.LAB.TEST.=192.168.1.2"), "duplicate")
	text := localDNSHTTP[[]localdns.Record](t, s, "localDNSImportPreview", localDNSImportBody(0, " SVc.lab.test. = 192.168.1.9\n"), "")
	if len(text) != 1 || text[0].Name != "svc.lab.test" || text[0].Enabled {
		t.Fatalf("text preview did not normalize as disabled: %+v", text)
	}
	const note = "私有 · fixture note"
	withNotes := localDNSHTTP[[]localdns.Record](t, s, "localDNSImportPreview",
		localDNSImportBody(0, `[{"name":"svc.lab.test","ipv4":"192.168.1.18","enabled":true,"note":"`+note+`"}]`), "")
	if len(withNotes) != 1 || !withNotes[0].Enabled || withNotes[0].Note != note {
		t.Fatalf("JSON export/import is not lossless: %+v", withNotes)
	}
	if _, err := os.Stat(opts.StatePath); !errors.Is(err, os.ErrNotExist) || s.localDNS.manager.Running() {
		t.Fatalf("preview changed resolver state: %v", err)
	}
	localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(0, false, withNotes...), "")
	localDNSHTTP[any](t, s, "localDNSApply", localDNSChangeBody(0, false), "已更新")
	localDNSHTTP[any](t, s, "localDNSImportPreview", localDNSImportBody(0, "new.lab.test=192.168.1.10"), "已更新")
	if after := localDNSHTTP[status](t, s, "status", nil, ""); !reflect.DeepEqual(after, start) {
		t.Fatalf("local DNS leaked into core configuration or status: %+v != %+v", after, start)
	}
	if err := os.WriteFile(opts.StatePath, []byte("broken-private-state"), 0600); err != nil {
		t.Fatal(err)
	}
	s.localDNS.close()
	s.localDNS = newLocalDNS(opts)
	defer s.localDNS.close()
	if view := localDNSHTTP[localDNSView](t, s, "localDNSList", nil, ""); view.Available || !strings.Contains(view.Problem, "未覆盖") {
		t.Fatalf("invalid store was not isolated: %+v", view)
	}
	localDNSHTTP[any](t, s, "localDNSApply", localDNSChangeBody(0, false), "未覆盖")
	if data, err := os.ReadFile(opts.StatePath); err != nil || string(data) != "broken-private-state" {
		t.Fatal("unreadable store was changed")
	}
}

func TestLocalDNSRealRPCLifecycle(t *testing.T) {
	binary := os.Getenv("TEST_DNSMASQ")
	if binary == "" {
		t.Skip("set TEST_DNSMASQ to a compatible absolute dnsmasq path")
	}
	opts := localDNSOptions(t.TempDir(), t.TempDir())
	opts.Dnsmasq, opts.Ports = binary, localDNSPorts(t)
	s := &service{localDNS: newLocalDNS(opts), state: State{Revision: 11}, transition: func(*Snapshot) error {
		t.Error("local DNS called Mihomo transition")
		return errors.New("unexpected core transition")
	}}
	defer s.localDNS.close()
	record := localdns.Record{Name: "Svc.lab.test.", IPv4: "192.168.40.8", Enabled: true}
	probe := func(name, kind, code, ipv4 string) {
		t.Helper()
		for _, transport := range []string{"udp", "tcp"} {
			reply := localDNSHTTP[localdns.ProbeResult](t, s, "localDNSProbe", localDNSCheckBody(name, kind, transport), "")
			if reply.Code != code || reply.IPv4 != ipv4 {
				t.Fatalf("%s %s %s = %+v, want %s %s", name, kind, transport, reply, code, ipv4)
			}
		}
	}
	view := localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(0, true, record), "")
	if !view.Running || !view.Enabled || view.Revision != 1 {
		t.Fatalf("opt-in did not activate managed resolver: %+v", view)
	}
	probe("SVC.LAB.TEST.", "A", "NOERROR", record.IPv4)
	for _, kind := range []string{"AAAA", "HTTPS", "SVCB"} {
		probe(record.Name, kind, "NODATA", "")
	}
	probe("child.svc.lab.test.", "A", "REFUSED", "")
	probe("peer.lab.test.", "A", "REFUSED", "")

	// Stop only the local DNS runtime. A fresh daemon component reads the
	// existing enable and does not change it after an unsuccessful replay.
	s.localDNS.close()
	blocked := func() net.Listener {
		t.Helper()
		l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: int(opts.Ports[0])})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}()
	defer blocked.Close()
	s.localDNS = newLocalDNS(opts)
	defer s.localDNS.close()
	localDNSHTTP[any](t, s, "localDNSReplay", nil, "未通过检查")
	view = localDNSHTTP[localDNSView](t, s, "localDNSList", nil, "")
	if !view.Enabled || view.Running || view.Revision != 1 || view.Problem == "" {
		t.Fatalf("replay failure altered the committed desired state: %+v", view)
	}
	probe(record.Name, "A", "SERVFAIL", "")
	_ = blocked.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { s.localDNS.supervise(ctx, 50*time.Millisecond); close(done) }()
	deadline := time.Now().Add(4 * time.Second)
	for !localDNSHTTP[localDNSView](t, s, "localDNSList", nil, "").Running {
		if time.Now().After(deadline) {
			t.Fatal("independent supervisor did not replay enabled state")
		}
		time.Sleep(20 * time.Millisecond)
	}
	probe(record.Name, "A", "NOERROR", record.IPv4)
	changed := record
	changed.IPv4 = "192.168.40.17"
	localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(1, true, changed), "")
	probe(record.Name, "A", "NOERROR", changed.IPv4)
	localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(2, true), "")
	probe(record.Name, "A", "REFUSED", "")
	localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(3, true, changed), "")
	s.mu.Lock()
	s.state.Draft = &Settings{DNS: &DNSSettings{Hosts: []string{"svc.lab.test=192.168.2.2"}}}
	s.mu.Unlock()
	view = localDNSHTTP[localDNSView](t, s, "localDNSApply", localDNSChangeBody(4, false, changed), "")
	if view.Enabled || view.Running || len(view.Records) != 1 || s.state.Revision != 11 {
		t.Fatalf("emergency disable discarded records or touched core revision: %+v", view)
	}
	probe(record.Name, "A", "REFUSED", "")
	cancel()
	<-done
	s.localDNS.close()
	localDNSHTTP[any](t, s, "localDNSList", nil, "正在停止")
}
