package localdns

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func fixtureProxy(t *testing.T, destination string) (netip.AddrPort, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var connects atomic.Int32
	s := &http.Server{ReadHeaderTimeout: 2 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != destination {
			http.Error(w, "unexpected destination", http.StatusBadRequest)
			return
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(25 * time.Second))
		connects.Add(1)
		_, _ = rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		if rw.Flush() == nil {
			_, _ = io.Copy(conn, rw)
		}
	})}
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return l.Addr().(*net.TCPAddr).AddrPort(), &connects
}

func launchCore(t *testing.T, binary string, upstream, proxy netip.AddrPort) (netip.AddrPort, netip.AddrPort, *exec.Cmd, <-chan struct{}) {
	t.Helper()
	dnsTCP, dnsUDP, dnsAddr := listenPair(t)
	mixedTCP, mixedUDP, mixedAddr := listenPair(t)
	dir := t.TempDir()
	resolver := []string{"udp://" + upstream.String()}
	cfg := map[string]any{
		"log-level": "error", "allow-lan": false, "bind-address": "127.0.0.1", "ipv6": true,
		"mixed-port": mixedAddr.Port(), "mode": "rule", "geo-auto-update": false, "find-process-mode": "off",
		"profile": map[string]any{"store-selected": false, "store-fake-ip": false},
		"dns": map[string]any{
			"enable": true, "listen": dnsAddr.String(), "ipv6": true, "enhanced-mode": "redir-host", "use-system-hosts": false,
			"nameserver": resolver, "default-nameserver": resolver, "direct-nameserver": resolver, "proxy-server-nameserver": resolver,
		},
		"proxies": []any{map[string]any{"name": "Fixture Proxy", "type": "http", "server": proxy.Addr().String(), "port": proxy.Port()}},
		"rules":   []string{"MATCH,Fixture Proxy"},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "core.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "core.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	// No controller, TUN, capture, subscriptions, or non-loopback upstreams.
	cmd := exec.Command(binary, "-d", dir, "-f", path)
	cmd.Stdout, cmd.Stderr = log, log
	for _, c := range []io.Closer{dnsTCP, dnsUDP, mixedTCP, mixedUDP} {
		_ = c.Close()
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-done
		if t.Failed() {
			b, _ := os.ReadFile(log.Name())
			t.Logf("fixture Mihomo log: %s", b)
		}
	})
	waitUntil(t, 5*time.Second, func() error {
		select {
		case <-done:
			return fmt.Errorf("fixture Mihomo exited")
		default:
		}
		return wireA(dnsAddr, "udp", "startup.lab.test.", public)
	})
	return dnsAddr, mixedAddr, cmd, done
}

func dialProxy(t *testing.T, addr netip.AddrPort, destination string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", addr.String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := fmt.Fprintf(c, "CONNECT %[1]s HTTP/1.1\r\nHost: %[1]s\r\n\r\n", destination); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("Mihomo failed to establish the fixture proxy tunnel: %v %v", resp, err)
	}
	return c, br
}

func TestMihomoKeepsPIDAndTunnelAcrossCRUD(t *testing.T) {
	binary := os.Getenv("TEST_MIHOMO")
	if binary == "" {
		t.Skip("set TEST_MIHOMO to the pinned compatible core")
	}
	dnsmasq := dnsmasqBinary(t)
	p, upstream := newPublic(t)
	// Even a broken rule would hit only this reserved loopback port, not an
	// Internet destination. The upstream proxy itself echoes without dialing.
	trap, unused, destination := listenPair(t)
	defer trap.Close()
	defer unused.Close()
	proxy, connects := fixtureProxy(t, destination.String())
	fallback, mixed, core, coreDone := launchCore(t, binary, upstream, proxy)
	pid := core.Process.Pid
	opts := newOptions(t, dnsmasq, fallback)
	m := openFixture(t, opts)
	front := serveDNS(t, m)
	assertA(t, front, service, public) // prime the original path before enabling
	types := []uint16{dns.TypeAAAA, dns.TypeSVCB, dns.TypeHTTPS}
	for _, typ := range types {
		r, err := wire(front, "udp", service, typ)
		if err != nil || len(r.Answer) != 1 {
			t.Fatalf("Mihomo did not return the prior upstream type %d: %v (%v)", typ, r, err)
		}
	}
	baseline := p.count(service)
	c, br := dialProxy(t, mixed, destination.String())
	echo := func(i int) error {
		want := fmt.Sprintf("echo-%06d\n", i)
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(c, want); err != nil {
			return err
		}
		got, err := br.ReadString('\n')
		if err != nil || got != want {
			return fmt.Errorf("existing tunnel echo %q: %q (%v)", want, got, err)
		}
		return nil
	}
	if err := echo(0); err != nil {
		t.Fatal(err)
	}
	var probes atomic.Int32
	stop, done := make(chan struct{}), make(chan struct{})
	var probeErr error
	go func() {
		defer close(done)
		for i := 1; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if err := echo(i); err != nil {
				probeErr = err
				return
			}
			// Each name is new, so this concurrently exercises Mihomo and
			// the existing upstream rather than relying on a cached answer.
			name := fmt.Sprintf("unmanaged-%d.lab.test.", i)
			for _, transport := range []string{"udp", "tcp"} {
				if err := wireA(front, transport, name, public); err != nil {
					probeErr = err
					return
				}
			}
			if p.count(name) == 0 {
				probeErr = fmt.Errorf("uncached query did not reach existing resolver: %s", name)
				return
			}
			probes.Add(1)
			time.Sleep(10 * time.Millisecond)
		}
	}()
	var once sync.Once
	finish := func() { once.Do(func() { close(stop); <-done }) }
	defer finish()
	apply(t, m, true, record(service, localIP))
	assertA(t, front, service, localIP)
	for _, typ := range types {
		assertEmpty(t, front, service, typ, dns.RcodeSuccess)
	}
	blocked, err := net.ListenPacket("udp4", loopback(opts.Ports[1]))
	if err != nil {
		t.Fatal(err)
	}
	updateErr := m.Apply(ctx, 1, true, []Record{record(service, otherIP)})
	_ = blocked.Close()
	if updateErr == nil || m.Snapshot().Revision != 1 {
		t.Fatalf("conflicting update was not rejected: %v", updateErr)
	}
	assertA(t, front, service, localIP)
	apply(t, m, true, record(service, otherIP), record(peer, localIP))
	assertA(t, front, service, otherIP)
	assertA(t, front, peer, localIP)
	if p.count(service) != baseline {
		t.Fatal("managed name was forwarded to the existing upstream")
	}
	apply(t, m, true, record(peer, localIP))
	assertA(t, front, service, public)
	apply(t, m, false)
	assertA(t, front, peer, public)
	finish()
	select {
	case <-coreDone:
		t.Fatal("fixture Mihomo exited during CRUD")
	default:
	}
	if probeErr != nil || probes.Load() < 2 {
		t.Fatalf("concurrent DNS/proxy probe interrupted or insufficient: %d (%v)", probes.Load(), probeErr)
	}
	if err := echo(999999); err != nil || connects.Load() != 1 || core.Process.Pid != pid {
		t.Fatalf("proxied tunnel or core identity changed: %v; connects=%d pid=%d (was %d)", err, connects.Load(), core.Process.Pid, pid)
	}
	t.Logf("same Mihomo PID; %d concurrent DNS/tunnel probes, one upstream CONNECT", probes.Load())
}
