package localdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
)

var ctx = context.Background()

const (
	service = "svc.lab.test."
	peer    = "peer.lab.test."
	localIP = "192.168.14.9"
	otherIP = "192.168.14.10"
	public  = "203.0.113.45" // synthetic, never dialed
)

func dnsmasqBinary(t *testing.T) string {
	t.Helper()
	p := os.Getenv("TEST_DNSMASQ")
	if p == "" {
		t.Skip("set TEST_DNSMASQ to an absolute compatible dnsmasq binary path")
	}
	return p
}

func listenPair(t *testing.T) (net.Listener, net.PacketConn, netip.AddrPort) {
	t.Helper()
	for i := 0; i < 5; i++ {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		u, err := net.ListenPacket("udp4", l.Addr().String())
		if err == nil {
			return l, u, l.Addr().(*net.TCPAddr).AddrPort()
		}
		_ = l.Close()
	}
	t.Fatal("cannot reserve a TCP/UDP pair for fixture")
	return nil, nil, netip.AddrPort{}
}

func serveDNS(t *testing.T, handler dns.Handler) netip.AddrPort {
	t.Helper()
	l, u, addr := listenPair(t)
	for _, s := range []*dns.Server{{Listener: l, Handler: handler}, {PacketConn: u, Handler: handler}} {
		started, done := make(chan struct{}), make(chan error, 1)
		s.NotifyStartedFunc = func() { close(started) }
		go func() { done <- s.ActivateAndServe() }()
		select {
		case <-started:
		case err := <-done:
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = s.Shutdown()
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
	return addr
}

type publicFixture struct {
	mu   sync.Mutex
	seen map[string]int
}

func (p *publicFixture) count(name string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seen[canonical(name)]
}

func (p *publicFixture) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	question := q.Question[0]
	p.mu.Lock()
	p.seen[canonical(question.Name)]++
	p.mu.Unlock()
	h := dns.RR_Header{Name: question.Name, Rrtype: question.Qtype, Class: dns.ClassINET, Ttl: 60}
	svcb := dns.SVCB{Hdr: h, Priority: 1, Target: ".", Value: []dns.SVCBKeyValue{&dns.SVCBIPv4Hint{Hint: []net.IP{net.ParseIP(public)}}}}
	r := new(dns.Msg).SetReply(q)
	r.RecursionAvailable = true
	switch question.Qtype {
	case dns.TypeA:
		r.Answer = []dns.RR{&dns.A{Hdr: h, A: net.ParseIP(public)}}
	case dns.TypeAAAA:
		r.Answer = []dns.RR{&dns.AAAA{Hdr: h, AAAA: net.ParseIP("2001:db8::45")}}
	case dns.TypeHTTPS:
		r.Answer = []dns.RR{&dns.HTTPS{SVCB: svcb}}
	case dns.TypeSVCB:
		r.Answer = []dns.RR{&svcb}
	}
	_ = w.WriteMsg(r)
}

func newPublic(t *testing.T) (*publicFixture, netip.AddrPort) {
	p := &publicFixture{seen: make(map[string]int)}
	return p, serveDNS(t, p)
}

func newOptions(t *testing.T, binary string, fallback netip.AddrPort) Options {
	t.Helper()
	l1, u1, a1 := listenPair(t)
	l2, u2, a2 := listenPair(t)
	_ = l1.Close()
	_ = u1.Close()
	_ = l2.Close()
	_ = u2.Close()
	dir := t.TempDir()
	return Options{StatePath: filepath.Join(dir, "localdns.json"), RuntimeDir: dir,
		Dnsmasq: binary, Ports: [2]uint16{a1.Port(), a2.Port()}, Fallback: fallback,
		ReservedNames: []string{"proxy-endpoint.lab.test.", "static.lab.test", "upstream.lab.test"}}
}

func openFixture(t *testing.T, opts Options) *Manager {
	t.Helper()
	m, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func record(name, ip string) Record { return Record{Name: name, IPv4: ip, Enabled: true} }

func apply(t *testing.T, m *Manager, enabled bool, records ...Record) {
	t.Helper()
	if err := m.Apply(ctx, m.Snapshot().Revision, enabled, records); err != nil {
		t.Fatal(err)
	}
}

func wire(addr netip.AddrPort, transport, name string, qtype uint16) (*dns.Msg, error) {
	return exchange(ctx, transport, addr.String(), new(dns.Msg).SetQuestion(dns.Fqdn(name), qtype))
}

func wireA(addr netip.AddrPort, transport, name, want string) error {
	r, err := wire(addr, transport, name, dns.TypeA)
	if err != nil {
		return err
	}
	if r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 {
		return fmt.Errorf("%s %s: unexpected response %v", transport, name, r)
	}
	a, ok := r.Answer[0].(*dns.A)
	if !ok || a.A.String() != want || (want != public && a.Hdr.Ttl != 0) {
		return fmt.Errorf("%s %s: expected %s, got %v", transport, name, want, r.Answer)
	}
	return nil
}

func assertA(t *testing.T, addr netip.AddrPort, name, want string) {
	t.Helper()
	for _, transport := range []string{"udp", "tcp"} {
		if err := wireA(addr, transport, name, want); err != nil {
			t.Fatal(err)
		}
	}
}

func assertEmpty(t *testing.T, addr netip.AddrPort, name string, typ uint16, rcode int) {
	t.Helper()
	for _, transport := range []string{"udp", "tcp"} {
		r, err := wire(addr, transport, name, typ)
		if err != nil || r.Rcode != rcode || len(r.Answer)+len(r.Ns)+len(r.Extra) != 0 {
			t.Fatalf("%s %s %s: want empty %s, got %v (%v)", transport, name, dns.TypeToString[typ], dns.RcodeToString[rcode], r, err)
		}
	}
}

func TestDefaultOffAndStrictInput(t *testing.T) {
	_, fallback := newPublic(t)
	opts := newOptions(t, "/not-a-real-dnsmasq-executable", fallback)
	m := openFixture(t, opts)
	front := serveDNS(t, m)
	if err := m.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if names, err := os.ReadDir(opts.RuntimeDir); err != nil || len(names) != 0 || m.active != nil || m.Snapshot().Enabled {
		t.Fatalf("default-off created state, files or process: %v, %v", names, err)
	}
	assertA(t, front, service, public)
	apply(t, m, false, record(service, localIP))
	assertA(t, front, service, public)
	if m.active != nil {
		t.Fatal("editing while disabled started a process")
	}
	start, _ := os.ReadFile(opts.StatePath)
	for _, rs := range [][]Record{
		{record("*.lab.test", localIP)}, {record("host\nno-hosts.lab.test", localIP)}, {record("locK.lab.test", localIP)},
		{record("svc.lab.test..", localIP)}, {record("svc", localIP)}, {record("127.0.0.1", localIP)},
		{record("svc.local", localIP)}, {record("x.localhost", localIP)}, {record("a.in-addr.arpa", localIP)},
		{record("proxy-endpoint.lab.test", localIP)}, {record("static.lab.test", localIP)}, {record("upstream.lab.test", localIP)},
		{record(service, "127.0.0.1")}, {record(service, "::1")}, {record(service, "0.0.0.0")},
		{record(service, "198.18.0.1")}, {record(service, "255.255.255.255")},
		{record(service, localIP), record(strings.ToUpper(service), otherIP)},
		{{Name: service, IPv4: localIP, Enabled: true, Note: "x\nport=53"}},
	} {
		if err := m.Apply(ctx, 1, true, rs); err == nil || strings.Contains(err.Error(), "dnsmasq syntax") {
			t.Errorf("bad input was not rejected before running dnsmasq: %+v, %v", rs, err)
		}
	}
	if err := m.Apply(ctx, 0, false, nil); !errors.Is(err, ErrRevision) {
		t.Fatalf("stale writer not rejected: %v", err)
	}
	after, _ := os.ReadFile(opts.StatePath)
	if string(start) != string(after) || m.Snapshot().Revision != 1 {
		t.Fatal("invalid input changed committed state")
	}
	for _, invalid := range [][2]uint16{{53, opts.Ports[1]}, {17892, opts.Ports[1]}, {fallback.Port(), opts.Ports[1]}, {opts.Ports[0], opts.Ports[0]}} {
		bad := opts
		bad.Ports = invalid
		if _, err := Open(bad); err == nil {
			t.Errorf("reserved/conflicting port list accepted: %v", invalid)
		}
	}
}

func TestRealDNSMasqExactCRUDAndReopen(t *testing.T) {
	binary := dnsmasqBinary(t)
	p, fallback := newPublic(t)
	opts := newOptions(t, binary, fallback)
	m := openFixture(t, opts)
	front := serveDNS(t, m)
	types := []uint16{dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB}
	for _, typ := range types {
		r, err := wire(front, "udp", service, typ)
		if err != nil || len(r.Answer) != 1 {
			t.Fatalf("missing prior public answer for type %d: %v, %v", typ, r, err)
		}
	}
	baseline := p.count(service)
	enabled := record("Svc.Lab.Test.", localIP)
	enabled.Note = "私有服务"
	apply(t, m, true, enabled)
	first := m.active
	assertA(t, front, strings.ToUpper(service), localIP)
	raw := netip.MustParseAddrPort(loopback(first.port))
	assertA(t, raw, service, localIP)
	for _, transport := range []string{"udp", "tcp"} {
		r, err := wire(raw, transport, "child."+service, dns.TypeA)
		if err != nil || len(r.Answer) != 0 {
			t.Fatalf("private dnsmasq leaked an answer for an unmanaged child: %v (%v)", r, err)
		}
	}
	cfg, err := os.ReadFile(filepath.Join(first.dir, "dnsmasq.conf"))
	if err != nil || !strings.Contains(string(cfg), "listen-address=127.0.0.1\nbind-interfaces\nno-resolv\nno-hosts\nno-dhcp-interface=lo\n") ||
		strings.Contains(string(cfg), enabled.Note) || strings.Contains(string(cfg), "dhcp-range=") || strings.Contains(string(cfg), "enable-ra") || strings.Contains(string(cfg), "server=") {
		t.Fatalf("unexpected DNS-only config: %s (%v)", cfg, err)
	}
	for _, typ := range types {
		assertEmpty(t, front, service, typ, dns.RcodeSuccess)
	}
	for _, name := range []string{"child." + service, "lab.test.", "svcc.lab.test.", peer} {
		assertA(t, front, name, public)
	}
	if p.count(service) != baseline {
		t.Fatal("managed QNAME reached fallback")
	}
	// A malformed multi-question query is rejected rather than bypassing the gate.
	q := new(dns.Msg).SetQuestion(peer, dns.TypeA)
	q.Question = append(q.Question, dns.Question{Name: service, Qtype: dns.TypeA, Qclass: dns.ClassINET})
	bad := m.resolve("udp", q)
	if bad.Rcode != dns.RcodeFormatError || p.count(service) != baseline {
		t.Fatal("multi-question DNS request was not rejected")
	}
	apply(t, m, true, record(service, otherIP), record(peer, localIP))
	if first.running() || first.port == m.active.port || first.cmd.Process.Pid == m.active.cmd.Process.Pid {
		t.Fatal("owned generation was not replaced and reaped")
	}
	assertA(t, front, service, otherIP)
	assertA(t, front, peer, localIP)
	// Save one previous snapshot as a fixture rollback, then re-apply it at a
	// new revision: no implicit rollback of unrelated settings.
	before := m.Snapshot()
	disabled := record(service, otherIP)
	disabled.Enabled = false
	apply(t, m, true, disabled) // per-record disable and deletion of peer
	assertA(t, front, service, public)
	assertA(t, front, peer, public)
	r, err := wire(front, "tcp", service, dns.TypeHTTPS)
	if err != nil || len(r.Answer) != 1 {
		t.Fatalf("disabled name did not regain original HTTPS answer: %v %v", r, err)
	}
	apply(t, m, before.Enabled, before.Records...)
	assertA(t, front, peer, localIP)
	apply(t, m, true, record(peer, localIP)) // remove service altogether
	assertA(t, front, service, public)
	saved := m.Snapshot()
	m.Close()
	fresh := openFixture(t, opts)
	front2 := serveDNS(t, fresh)
	assertEmpty(t, front2, peer, dns.TypeA, dns.RcodeServerFailure)
	if err := fresh.Replay(ctx); err != nil || !reflect.DeepEqual(fresh.Snapshot(), saved) {
		t.Fatalf("replay changed durable state or failed: %v", err)
	}
	assertA(t, front2, peer, localIP)
	pid := fresh.active.cmd.Process.Pid
	if err := fresh.Replay(ctx); err != nil || fresh.active.cmd.Process.Pid != pid {
		t.Fatalf("healthy replay was not idempotent: %v", err)
	}
	apply(t, fresh, false, saved.Records...)
	assertA(t, front2, peer, public)
	if fresh.active != nil || checkPort(loopback(opts.Ports[0])) != nil || checkPort(loopback(opts.Ports[1])) != nil {
		t.Fatal("disable did not release owned ports")
	}
}

func TestRealDNSMasqFailureKeepsLastGood(t *testing.T) {
	binary := dnsmasqBinary(t)
	p, fallback := newPublic(t)
	opts := newOptions(t, binary, fallback)
	// Isolate fault injection to a wrapper in the temporary runtime dir.
	wrapper := filepath.Join(opts.RuntimeDir, "dnsmasq-fixture")
	fault := filepath.Join(opts.RuntimeDir, "fault")
	t.Setenv("SAILVIA_FIXTURE_DNSMASQ", binary)
	t.Setenv("SAILVIA_FIXTURE_FAULT", fault)
	script := `#!/bin/sh
case "$(/bin/cat "$SAILVIA_FIXTURE_FAULT" 2>/dev/null)" in
  syntax) exit 21;;
  exit) for arg do [ "$arg" = --test ] && exit 0; done; exit 22;;
  probe) for arg do [ "$arg" = --test ] && exit 0; done; exec /bin/sleep 30;;
esac
exec "$SAILVIA_FIXTURE_DNSMASQ" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	opts.Dnsmasq = wrapper
	m := openFixture(t, opts)
	front := serveDNS(t, m)
	apply(t, m, true, record(service, localIP))
	good := m.active
	start, err := os.ReadFile(opts.StatePath)
	if err != nil {
		t.Fatal(err)
	}
	assertPreserved := func() {
		t.Helper()
		got, err := os.ReadFile(opts.StatePath)
		if err != nil || string(got) != string(start) || m.Snapshot().Revision != 1 || m.active != good || !good.running() {
			t.Fatalf("last known-good state changed: %v", err)
		}
		assertA(t, front, service, localIP)
		assertA(t, front, peer, public)
	}
	edit := func(c context.Context) error {
		return m.Apply(c, 1, true, []Record{record(service, otherIP), record(peer, otherIP)})
	}
	for _, transport := range []string{"tcp", "udp"} {
		addr := loopback(opts.Ports[1])
		var blocker interface{ Close() error }
		if transport == "tcp" {
			blocker, err = net.Listen("tcp4", addr)
		} else {
			blocker, err = net.ListenPacket("udp4", addr)
		}
		if err != nil {
			t.Fatal(err)
		}
		updateErr := edit(ctx)
		_ = blocker.Close()
		if updateErr == nil || !strings.Contains(updateErr.Error(), strings.ToUpper(transport)) {
			t.Fatalf("%s conflict not detected: %v", transport, updateErr)
		}
		assertPreserved()
	}
	for mode, want := range map[string]string{"syntax": "syntax check", "exit": "exited", "probe": "readiness"} {
		if err := os.WriteFile(fault, []byte(mode), 0600); err != nil {
			t.Fatal(err)
		}
		if err := edit(ctx); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s not diagnosed: %v", mode, err)
		}
		assertPreserved()
		if err := checkPort(loopback(opts.Ports[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(fault); err != nil {
		t.Fatal(err)
	}
	// Hold a fully validated candidate before publication. Queries still
	// see the old generation and fallback; an interrupted commit keeps it.
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	updateContext, cancel := context.WithCancel(ctx)
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer func() { cancel(); unblock() }()
	m.commit = func(path string, state Snapshot, beforeRename func() error) error {
		return writeSnapshot(path, state, func() error {
			close(entered)
			<-release
			return beforeRename()
		})
	}
	go func() { finished <- edit(updateContext) }()
	select {
	case <-entered:
	case err := <-finished:
		t.Fatalf("candidate did not reach commit: %v", err)
	}
	assertPreserved()
	cancel()
	unblock()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected interrupted commit result: %v", err)
	}
	assertPreserved()
	m.commit = writeSnapshot
	if err := good.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-good.done
	baseline := p.count(service)
	assertEmpty(t, front, service, dns.TypeA, dns.RcodeServerFailure)
	assertEmpty(t, front, service, dns.TypeHTTPS, dns.RcodeSuccess)
	assertA(t, front, peer, public)
	if err := os.WriteFile(fault, []byte("exit"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Replay(ctx); err == nil {
		t.Fatal("replay unexpectedly succeeded after injected process failure")
	}
	assertEmpty(t, front, service, dns.TypeA, dns.RcodeServerFailure)
	if p.count(service) != baseline {
		t.Fatal("failure leaked managed name to fallback")
	}
	if err := os.Remove(fault); err != nil {
		t.Fatal(err)
	}
	if err := m.Replay(ctx); err != nil || m.Snapshot().Revision != 1 {
		t.Fatalf("genuine recovery failed: %v", err)
	}
	assertA(t, front, service, localIP)
	hung := m.active
	if err := hung.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	assertA(t, front, peer, public)
	if err := m.Replay(ctx); err != nil || m.Snapshot().Revision != 1 || m.active.port == hung.port || hung.running() {
		t.Fatalf("unresponsive dnsmasq was not replaced safely: %v", err)
	}
	assertA(t, front, service, localIP)
	if p.count(service) != baseline {
		t.Fatal("replay leaked managed name to fallback")
	}
	entries, err := filepath.Glob(filepath.Join(opts.RuntimeDir, "dnsmasq-*", "dnsmasq.conf"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("candidate/old runtime directories leaked: %v (%v)", entries, err)
	}
}

func TestCorruptStateIsNotTreatedAsDisabled(t *testing.T) {
	_, fallback := newPublic(t)
	opts := newOptions(t, "/not-a-real-dnsmasq-executable", fallback)
	for _, data := range []string{"null", "{}", `{"revision":1,"enabled":true,"records":[]} {}`, `{"revision":1,"enabled":false,"records":[],"typo":true}`, `{"revision":1,"records":[]}`, `{"revision":1,"enabled":false}`, `{"revision":1,"enabled":true,"records":[{"name":"bad","ipv4":"0.0.0.0","enabled":true}]}`} {
		if err := os.WriteFile(opts.StatePath, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(opts); err == nil {
			t.Fatalf("accepted invalid snapshot %q", data)
		}
		got, err := os.ReadFile(opts.StatePath)
		if err != nil || string(got) != data {
			t.Fatalf("unreadable state was modified: %v", err)
		}
	}
	if err := os.Remove(opts.StatePath); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(opts.RuntimeDir, "target")
	if err := os.WriteFile(target, []byte(`{"revision":1,"enabled":false,"records":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, opts.StatePath); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(opts); err == nil {
		t.Fatal("accepted a symlink instead of a private snapshot file")
	}
}

func TestInterruptedAtomicWriteCleansTemp(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "occupied")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeSnapshot(blocked, Snapshot{Revision: 1}, func() error { return nil }); err == nil {
		t.Fatal("rename into a directory unexpectedly succeeded")
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != "occupied" {
		t.Fatalf("failed commit left a temporary file: %v (%v)", files, err)
	}
}

func waitUntil(t *testing.T, maxWait time.Duration, check func() error) {
	t.Helper()
	deadline := time.Now().Add(maxWait)
	for {
		err := check()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
