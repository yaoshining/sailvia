package localdns

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/miekg/dns"

	"sailvia/internal/procguard"
)

const queryTimeout = 400 * time.Millisecond

var probeIP = netip.MustParseAddr("192.0.2.199")

type generation struct {
	port      uint16
	probeName string
	dir       string
	cmd       *exec.Cmd
	done      chan struct{}
	exit      error // written before done closes
	readers   sync.WaitGroup
}

func (g *generation) running() bool {
	if g == nil {
		return false
	}
	select {
	case <-g.done:
		return false
	default:
		return true
	}
}

func (g *generation) stop() {
	if g == nil {
		return
	}
	g.readers.Wait()
	if g.running() {
		_ = g.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-g.done:
		case <-time.After(500 * time.Millisecond):
			_ = g.cmd.Process.Kill()
		}
	}
	<-g.done
	_ = os.RemoveAll(g.dir)
}

func checkPort(addr string) error {
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		return fmt.Errorf("TCP %s unavailable: %w", addr, err)
	}
	defer tcp.Close()
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return fmt.Errorf("UDP %s unavailable: %w", addr, err)
	}
	return udp.Close()
}

func config(port uint16, probe string, routes map[string]netip.Addr) string {
	lines := []string{
		fmt.Sprintf("port=%d", port), "listen-address=127.0.0.1", "bind-interfaces",
		"no-resolv", "no-hosts", "no-dhcp-interface=lo", "cache-size=0", "local-ttl=0",
		"log-facility=-", "host-record=" + probe + "," + probeIP.String(),
	}
	names := make([]string, 0, len(routes))
	for name := range routes {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		lines = append(lines, "host-record="+name+","+routes[name].String())
	}
	return strings.Join(lines, "\n") + "\n"
}

func (m *Manager) prepare(ctx context.Context, enabled bool, routes map[string]netip.Addr) (*generation, error) {
	if !enabled {
		return nil, nil
	}
	port := m.options.Ports[0]
	if m.active != nil && m.active.port == port {
		port = m.options.Ports[1]
	}
	addr := loopback(port)
	if err := checkPort(addr); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(m.options.RuntimeDir, "dnsmasq-")
	if err != nil {
		return nil, fmt.Errorf("prepare dnsmasq runtime directory: %w", err)
	}
	var g *generation
	ready := false
	defer func() {
		if !ready {
			g.stop()
			_ = os.RemoveAll(dir)
		}
	}()
	var token [12]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	probe := hex.EncodeToString(token[:]) + ".sailvia.invalid"
	conf := filepath.Join(dir, "dnsmasq.conf")
	if err := os.WriteFile(conf, []byte(config(port, probe, routes)), 0600); err != nil {
		return nil, fmt.Errorf("write private dnsmasq configuration: %w", err)
	}
	preflight, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := []string{"--conf-file=" + conf, "--pid-file"}
	if output, err := exec.CommandContext(preflight, m.options.Dnsmasq, append(args, "--test")...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("dnsmasq syntax check: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	if err := preflight.Err(); err != nil {
		return nil, err
	}
	// No resolv.conf, system daemon scripts, syslog, or PID file. Wait only
	// on the process we started; never signal based on a file or port PID.
	// Pass the private configuration on stdin so an unprivileged process
	// never needs access to the daemon's private directory or its state.
	input, err := os.Open(conf)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	cmd := exec.Command(m.options.Dnsmasq, "--conf-file=-", "--pid-file", "--keep-in-foreground")
	cmd.Stdin = input
	if err := procguard.ArmDNSWorker(cmd); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start dnsmasq: %w", err)
	}
	g = &generation{port: port, dir: dir, cmd: cmd, done: make(chan struct{}), probeName: probe}
	child := g
	go func() { child.exit = cmd.Wait(); close(child.done) }()
	if err := g.verify(preflight, routes); err != nil {
		return nil, err
	}
	ready = true
	return g, nil
}

func (g *generation) verify(ctx context.Context, routes map[string]netip.Addr) error {
	for {
		if !g.running() {
			return fmt.Errorf("dnsmasq exited before readiness (status %v)", g.exit)
		}
		// A generation-specific name proves that both listeners are from
		// this candidate, rather than an unrelated server on a raced port.
		if g.probe(ctx, g.probeName, probeIP) == nil {
			break
		}
		select {
		case <-g.done:
			return fmt.Errorf("dnsmasq exited before readiness (status %v)", g.exit)
		case <-ctx.Done():
			return fmt.Errorf("dnsmasq TCP/UDP readiness probe: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	for name, ip := range routes {
		if err := g.probe(ctx, name, ip); err != nil {
			return fmt.Errorf("dnsmasq record validation for %s: %w", name, err)
		}
	}
	if !g.running() {
		return fmt.Errorf("dnsmasq exited during record validation (status %v)", g.exit)
	}
	return nil
}

func (g *generation) probe(ctx context.Context, name string, ip netip.Addr) error {
	q := new(dns.Msg).SetQuestion(dns.Fqdn(name), dns.TypeA)
	for _, network := range []string{"udp", "tcp"} {
		if err := g.checkA(ctx, network, q, ip); err != nil {
			return fmt.Errorf("%s: %w", network, err)
		}
	}
	return nil
}

func (g *generation) checkA(ctx context.Context, network string, q *dns.Msg, ip netip.Addr) error {
	if !g.running() {
		return errors.New("managed dnsmasq not running")
	}
	answer, err := exchange(ctx, network, loopback(g.port), q)
	if err != nil {
		return err
	}
	if !g.running() || answer.Truncated || answer.Rcode != dns.RcodeSuccess || len(answer.Answer) != 1 {
		return errors.New("unexpected managed dnsmasq answer")
	}
	a, ok := answer.Answer[0].(*dns.A)
	if !ok || !strings.EqualFold(a.Hdr.Name, q.Question[0].Name) || a.Hdr.Class != dns.ClassINET {
		return errors.New("unexpected managed dnsmasq answer type or owner")
	}
	got, _ := netip.AddrFromSlice(a.A)
	if got.Unmap() != ip {
		return errors.New("managed dnsmasq answer does not match the active record")
	}
	return nil
}

func exchange(ctx context.Context, network, addr string, q *dns.Msg) (*dns.Msg, error) {
	return exchangeTimeout(ctx, network, addr, q, queryTimeout)
}

func exchangeTimeout(ctx context.Context, network, addr string, q *dns.Msg, limit time.Duration) (*dns.Msg, error) {
	client := &dns.Client{Net: network, Timeout: limit}
	resp, _, err := client.ExchangeContext(ctx, q, addr)
	if err != nil {
		return nil, err
	}
	if !resp.Response || resp.Opcode != q.Opcode || len(resp.Question) != 1 ||
		resp.Question[0].Qclass != q.Question[0].Qclass || resp.Question[0].Qtype != q.Question[0].Qtype ||
		!strings.EqualFold(resp.Question[0].Name, q.Question[0].Name) {
		return nil, errors.New("unexpected DNS response question")
	}
	return resp, nil
}
