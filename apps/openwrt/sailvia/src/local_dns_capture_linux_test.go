package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"sailvia/internal/localdns"
)

const (
	captureClientIP = "192.168.81.2"
	captureRouterIP = "192.168.81.1"
	captureDNSDest  = "192.0.2.53:53" // not a local socket or the dispatch port
	captureEchoDest = "192.0.2.80:18443"
	captureName     = "svc.fixture.test."
	captureNode     = "node.fixture.test."
	capturePublicIP = "192.0.2.89"
)

// Executed only in the isolated client namespace via nsenter. No operation
// uses a socket addressed to the private resolver or its Mihomo fallback.
func TestCapturedLocalDNSClient(t *testing.T) {
	mode := os.Getenv("SVCAP_HELPER")
	if mode == "" {
		t.Skip("client subprocess only")
	}
	if got, _ := os.Readlink("/proc/self/ns/net"); got == "" || got != os.Getenv("SVCAP_CLIENT_NS") || got == os.Getenv("SVCAP_OUTSIDE_NET") {
		t.Fatal("not in the isolated fixture client namespace")
	}
	if mode == "echo" {
		c, err := net.DialTimeout("tcp4", captureEchoDest, 4*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		fmt.Println("ready")
		reader, input := bufio.NewReader(c), bufio.NewScanner(os.Stdin)
		for input.Scan() {
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			if _, err := fmt.Fprintln(c, input.Text()); err != nil {
				t.Fatal(err)
			}
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			fmt.Print(line)
		}
		return
	}
	params := strings.Split(mode, " ")
	if len(params) != 5 {
		t.Fatal("invalid client probe")
	}
	network, source, target, name, typ := params[0], params[1], params[2], params[3], params[4]
	var addr net.Addr = &net.UDPAddr{IP: net.ParseIP(source)}
	if network == "tcp" {
		addr = &net.TCPAddr{IP: net.ParseIP(source)}
	}
	// miekg/dns does not apply Client.Timeout to a supplied net.Dialer.
	// An absolute deadline bounds both a dropped TCP SYN and the DNS read.
	ctx, cancel := context.WithTimeout(context.Background(), 1400*time.Millisecond)
	defer cancel()
	c := dns.Client{Net: network, Dialer: &net.Dialer{LocalAddr: addr}}
	r, _, err := c.ExchangeContext(ctx, new(dns.Msg).SetQuestion(name, dns.StringToType[typ]), target)
	if err != nil {
		fmt.Println("NO-REPLY")
		return
	}
	if len(r.Answer) == 0 {
		fmt.Println(dns.RcodeToString[r.Rcode])
	} else if a, ok := r.Answer[0].(*dns.A); ok {
		fmt.Println(a.A.String())
	} else {
		fmt.Println(dns.TypeToString[r.Answer[0].Header().Rrtype])
	}
}

func fixtureDNS(t *testing.T, addr string, answer func(dns.Question) string) string {
	t.Helper()
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenPacket("udp4", tcp.Addr().String())
	if err != nil {
		_ = tcp.Close()
		t.Fatal(err)
	}
	h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg).SetReply(q)
		if len(q.Question) == 1 {
			if rr := answer(q.Question[0]); rr != "" {
				value, err := dns.NewRR(q.Question[0].Name + " 10 IN " + rr)
				if err == nil {
					r.Answer = []dns.RR{value}
				}
			}
		}
		_ = w.WriteMsg(r)
	})
	for _, s := range []*dns.Server{{Listener: tcp, Handler: h}, {PacketConn: udp, Handler: h}} {
		ready := make(chan struct{})
		s.NotifyStartedFunc = func() { close(ready) }
		go func() { _ = s.ActivateAndServe() }()
		<-ready
		t.Cleanup(func() { _ = s.Shutdown() })
	}
	return tcp.Addr().String()
}

func TestCapturedLocalDNSFlow(t *testing.T) {
	clientPID := os.Getenv("SVCAP_CLIENT_PID")
	if clientPID == "" {
		t.Skip("run through the isolated Linux capture fixture")
	}
	for _, ns := range []string{"net", "mnt", "pid"} {
		outside := os.Getenv("SVCAP_OUTSIDE_" + strings.ToUpper(ns))
		inside, err := os.Readlink("/proc/self/ns/" + ns)
		if outside == "" || err != nil || inside == outside {
			t.Fatal("refusing to apply fixture firewall without independent namespaces")
		}
	}
	pid, err := strconv.Atoi(clientPID)
	if err != nil || pid < 2 {
		t.Fatal("invalid fixture client PID")
	}
	clientNS := "/proc/" + clientPID + "/ns/net"
	clientLink, _ := os.Readlink(clientNS)
	ownLink, _ := os.Readlink("/proc/self/ns/net")
	if clientLink == "" || clientLink == ownLink || clientLink == os.Getenv("SVCAP_OUTSIDE_NET") {
		t.Fatal("client must be in a separate isolated namespace")
	}
	firewallBackend = os.Getenv("SVCAP_BACKEND")
	if firewallBackend != "fw3" && firewallBackend != "fw4" || os.Getenv("TEST_DNSMASQ") == "" || os.Getenv("TEST_MIHOMO") == "" {
		t.Fatal("fixture binaries/backend not set")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client := func(ctx context.Context, args string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, "nsenter", "--net="+clientNS, "--", exe, "-test.run=^TestCapturedLocalDNSClient$")
		cmd.Env = append(os.Environ(), "SVCAP_HELPER="+args, "SVCAP_CLIENT_NS="+clientLink)
		return cmd
	}
	ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
	defer cancel()
	query := func(network, source, dest, name, typ string) (string, error) {
		probeCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		out, err := client(probeCtx, strings.Join([]string{network, source, dest, name, typ}, " ")).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("client query: %w: %s", err, out)
		}
		line, _, _ := strings.Cut(string(out), "\n")
		return line, nil
	}
	assertQuery := func(source, dest, name, typ, want string) {
		t.Helper()
		for _, network := range []string{"udp", "tcp"} {
			if got, err := query(network, source, dest, name, typ); err != nil || got != want {
				t.Fatalf("%s %s -> %s, %s %s: got %s, want %s (%v)", network, source, dest, name, typ, got, want, err)
			}
		}
	}
	assert := func(name, typ, want string) { assertQuery(captureClientIP, captureDNSDest, name, typ, want) }

	var serviceHits, unrelatedHits, nodeHits, connects atomic.Int32
	direct := fixtureDNS(t, "127.0.0.1:0", func(q dns.Question) string {
		switch {
		case strings.EqualFold(q.Name, captureName):
			serviceHits.Add(1)
		case strings.HasPrefix(q.Name, "parallel-"):
			unrelatedHits.Add(1)
		case q.Name == captureNode:
			return "" // the proxy cannot connect through the business resolver
		}
		switch q.Qtype {
		case dns.TypeA:
			return "A " + capturePublicIP
		case dns.TypeAAAA:
			return "AAAA 2001:db8::89"
		case dns.TypeHTTPS:
			return "HTTPS 1 . ipv4hint=" + capturePublicIP
		case dns.TypeSVCB:
			return "SVCB 1 . ipv4hint=" + capturePublicIP
		}
		return ""
	})
	nodeDNS := fixtureDNS(t, "127.0.0.1:0", func(q dns.Question) string {
		if q.Name == captureNode && q.Qtype == dns.TypeA {
			nodeHits.Add(1)
			return "A 127.0.0.1"
		}
		return ""
	})
	system := fixtureDNS(t, captureRouterIP+":53", func(dns.Question) string { return "A 192.0.2.83" })
	proxy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyServer := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != captureEchoDest {
			http.Error(w, "unexpected fixture destination", http.StatusBadRequest)
			return
		}
		c, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer c.Close()
		connects.Add(1)
		_, _ = rw.WriteString("HTTP/1.1 200 Connection established\r\n\r\n")
		if rw.Flush() == nil {
			_, _ = io.Copy(c, rw)
		}
	})}
	go func() { _ = proxyServer.Serve(proxy) }()
	t.Cleanup(func() { _ = proxyServer.Close() })

	if err := os.MkdirAll(runDir, 0700); err != nil { // fw3's real ownership marker, inside private /run
		t.Fatal(err)
	}
	dir := t.TempDir()
	opts := localDNSOptions(dir, dir)
	opts.Dnsmasq, opts.Fallback = os.Getenv("TEST_DNSMASQ"), dnsCoreFallback
	snap := &Snapshot{Revision: 1, Settings: Settings{
		Device: captureClientIP, Default: "proxy", Selected: "Fixture",
		DNS: &DNSSettings{Direct: direct, NodeResolvers: []NodeDNSPolicy{{Match: strings.TrimSuffix(captureNode, "."), Resolver: nodeDNS}}},
	}, Nodes: []map[string]any{{"name": "Fixture", "type": "http", "server": strings.TrimSuffix(captureNode, "."), "port": proxy.Addr().(*net.TCPAddr).Port}}}
	lan := scope{device: captureClientIP, iface: "fixture-lan", subnets: []string{"192.168.81.0/24"}, dnsIPv4: netip.MustParseAddr(captureRouterIP)}
	coreBinary := os.Getenv("TEST_MIHOMO")
	start := func(attached, testFailedBind bool) *service {
		t.Helper()
		s := &service{dir: dir, coreSocket: filepath.Join(dir, "core.sock"), binary: coreBinary,
			state: State{Active: snap, Enabled: true}, captureDNS: attached, localDNS: newLocalDNS(opts)}
		t.Cleanup(func() { _ = s.stopRuntime(); s.localDNS.close() })
		if err := s.localDNS.replay(ctx); err != nil {
			t.Fatal(err)
		}
		if attached {
			if err := s.preflightCaptureDNS(snap, lan); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := s.validate(snap)
		if err != nil {
			t.Fatal(err)
		}
		// Real rule/key/route installation, without a physical ubus LAN or
		// host fw3/fw4 policy manager. No substituted firewall binaries.
		for _, step := range []func() error{
			func() error { return prepareNetwork(lan) }, setupRoutes,
			func() error { return s.launch(cfg, s.dataDir(snap)) },
		} {
			if err := step(); err != nil {
				t.Fatal(err)
			}
		}
		if testFailedBind {
			block, err := net.ListenPacket("udp4", captureRouterIP+":17892")
			if err != nil {
				t.Fatal(err)
			}
			err = s.attachNetwork(lan)
			_ = block.Close()
			if err == nil || s.dnsIngress != nil {
				t.Fatal("published an ingress with a conflicting UDP port")
			}
		}
		if err := s.attachNetwork(lan); err != nil {
			t.Fatal(err)
		}
		return s
	}
	stop := func(s *service) {
		t.Helper()
		if err := s.stopRuntime(); err != nil {
			t.Fatal(err)
		}
		s.localDNS.close()
	}
	baseline := start(false, false)
	assert(captureName, "A", capturePublicIP)
	assertQuery("192.168.81.3", system, captureName, "A", "192.0.2.83")
	stop(baseline)

	s := start(true, true)
	core := s.active
	assert(captureName, "A", capturePublicIP) // module default off; still captured
	for _, typ := range []string{"HTTPS", "SVCB"} {
		assert(captureName, typ, typ) // warm existing non-A hits before activation
	}
	assertQuery(captureClientIP, captureRouterIP+":17892", captureName, "A", "NO-REPLY")
	assertQuery("192.168.81.3", system, captureName, "A", "192.0.2.83")
	assertQuery(captureClientIP, system, captureName, "A", capturePublicIP)
	t.Log("both protocols captured with module off; direct dispatcher access blocked and unselected system DNS unchanged")
	before := serviceHits.Load()
	coreJSON, _ := os.ReadFile(filepath.Join(dir, "core.json"))
	routes, err := command("", "ip", "-4", "rule", "show")
	if err != nil {
		t.Fatal(err)
	}
	echo := client(ctx, "echo")
	echo.Stderr = os.Stderr
	stdin, _ := echo.StdinPipe()
	stdout, _ := echo.StdoutPipe()
	if err := echo.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = echo.Process.Kill(); _ = echo.Wait() })
	echoOut := bufio.NewReader(stdout)
	if line, err := echoOut.ReadString('\n'); line != "ready\n" || err != nil {
		t.Fatalf("captured tunnel setup: %q (%v)", line, err)
	}
	work := make(chan struct{})
	probes := make(chan error, 1)
	var count atomic.Int32
	go func() {
		for round := 0; ; round++ {
			select {
			case <-work:
				probes <- nil
				return
			default:
			}
			line := fmt.Sprintf("echo-%d\n", round)
			if _, err := io.WriteString(stdin, line); err != nil {
				probes <- err
				return
			}
			if got, err := echoOut.ReadString('\n'); err != nil || got != line {
				probes <- fmt.Errorf("existing tunnel interrupted: %q (%v)", got, err)
				return
			}
			for _, proto := range []string{"udp", "tcp"} {
				name := fmt.Sprintf("parallel-%d-%s.fixture.test.", round, proto)
				if got, err := query(proto, captureClientIP, captureDNSDest, name, "A"); err != nil || got != capturePublicIP {
					probes <- fmt.Errorf("parallel %s DNS: %s (%v)", proto, got, err)
					return
				}
			}
			count.Add(1)
		}
	}()
	finished := false
	defer func() {
		if !finished {
			close(work)
			<-probes
		}
	}()

	record := localdns.Record{Name: "SvC.Fixture.Test.", IPv4: "192.168.81.28", Enabled: true}
	apply := func(rev uint64, enabled bool, records ...localdns.Record) (any, error) {
		return s.handleLocalDNS(ctx, "localDNSApply", localDNSRequest{Change: &localDNSChange{
			Revision: &rev, Enabled: &enabled, Records: append([]localdns.Record{}, records...),
		}})
	}
	commit := func(rev uint64, enabled bool, records ...localdns.Record) {
		t.Helper()
		result, err := apply(rev, enabled, records...)
		if err != nil || !result.(localDNSView).Captured || result.(localDNSView).Revision != rev+1 {
			t.Fatalf("captured record transaction: %v (%v)", result, err)
		}
	}
	commit(0, true, record)
	assert(captureName, "A", record.IPv4)
	for _, typ := range []string{"AAAA", "HTTPS", "SVCB"} {
		assert(captureName, typ, "NOERROR")
	}
	for _, other := range []string{"child." + captureName, "sibling.fixture.test.", "fixture.test."} {
		assert(other, "A", capturePublicIP)
	}
	if _, err := apply(0, true, record); err == nil {
		t.Fatal("accepted stale revision")
	}
	invalid := localdns.Record{Name: captureNode, IPv4: record.IPv4, Enabled: true}
	if _, err := apply(1, true, invalid); err == nil {
		t.Fatal("accepted reserved proxy endpoint")
	}
	conflicting := *snap
	conflicting.Settings.DNS = &DNSSettings{Hosts: []string{"svc.fixture.test=192.0.2.20"}}
	if err := s.preflightCaptureDNS(&conflicting, lan); err == nil {
		t.Fatal("core apply accepted live managed name conflict")
	}
	block, err := net.ListenPacket("udp4", "127.0.0.1:15386")
	if err != nil {
		t.Fatal(err)
	}
	newIP := record
	newIP.IPv4 = "192.168.81.29"
	_, err = apply(1, true, newIP)
	_ = block.Close()
	if err == nil {
		t.Fatal("accepted candidate with busy port")
	}
	assert(captureName, "A", record.IPv4)
	commit(1, true, newIP)
	assert(captureName, "A", newIP.IPv4)

	worker := 0
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, file := range files {
		data, _ := os.ReadFile(file)
		if strings.HasSuffix(string(data), "\x00--conf-file=-\x00--pid-file\x00--keep-in-foreground\x00") {
			worker, _ = strconv.Atoi(filepath.Base(filepath.Dir(file)))
			break
		}
	}
	if worker == 0 || syscall.Kill(worker, syscall.SIGKILL) != nil {
		t.Fatal("could not stop isolated resolver child")
	}
	for deadline := time.Now().Add(time.Second); s.localDNS.manager.Running() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	assert(captureName, "A", "SERVFAIL")
	assert("fault.fixture.test.", "A", capturePublicIP)
	if _, err := s.handleLocalDNS(ctx, "localDNSReplay", localDNSRequest{}); err != nil {
		t.Fatal(err)
	}
	assert(captureName, "A", newIP.IPv4)
	if serviceHits.Load() != before {
		t.Fatal("managed queries leaked to the original upstream")
	}
	newIP.Enabled = false
	commit(2, true, newIP)
	assert(captureName, "A", capturePublicIP)
	peer := localdns.Record{Name: "added.fixture.test", IPv4: record.IPv4, Enabled: true}
	commit(3, true, record, peer)
	assert(peer.Name+".", "A", peer.IPv4)
	commit(4, true, peer)
	assert(captureName, "A", capturePublicIP)
	commit(5, false, peer)
	assert(peer.Name+".", "A", capturePublicIP)
	commit(6, true, record)

	close(work)
	probeErr := <-probes
	finished = true
	currentConfig, _ := os.ReadFile(filepath.Join(dir, "core.json"))
	currentRoutes, err := command("", "ip", "-4", "rule", "show")
	if err != nil || string(routes) != string(currentRoutes) || string(coreJSON) != string(currentConfig) || s.active != core || !ownsListeners(core.cmd.Process.Pid, true) {
		t.Fatal("core or routes changed during DNS transactions")
	}
	var current [32]byte
	if firewallBackend == "fw3" {
		current, err = legacyFingerprint(false)
	} else {
		current, err = nftFingerprint(false)
	}
	if err != nil || current != core.legacyRules {
		t.Fatalf("capture rules changed: %v", err)
	}
	var groupState struct{ Now string }
	if err := coreRequest(s.coreSocket, http.MethodGet, "/proxies/"+url.PathEscape(group), "", &groupState); err != nil || groupState.Now != "Fixture" || nodeHits.Load() == 0 {
		t.Fatalf("proxy choice or separate node DNS not observed: %+v (%v), node hits=%d", groupState, err, nodeHits.Load())
	}
	if probeErr != nil || count.Load() < 2 || unrelatedHits.Load() < count.Load()*2 || connects.Load() != 1 {
		t.Fatalf("parallel probes=%d upstream=%d connects=%d error=%v", count.Load(), unrelatedHits.Load(), connects.Load(), probeErr)
	}
	_ = stdin.Close()
	assertQuery("192.168.81.3", system, captureName, "A", "192.0.2.83")
	t.Logf("%s actual LAN REDIRECT and TPROXY: %d concurrent UDP+TCP DNS and tunnel probes, Mihomo PID %d, one upstream CONNECT", firewallBackend, count.Load(), core.cmd.Process.Pid)
	stop(s)
	s = start(true, false)
	if s.localDNS.manager.Snapshot().Revision != 7 {
		t.Fatal("restart did not replay the committed revision")
	}
	assert(captureName, "A", record.IPv4)
	stop(s)
	s = start(false, false)
	assert(captureName, "A", capturePublicIP) // attachment removed; saved record remains private
	stop(s)
	assertQuery(captureClientIP, system, captureName, "A", "192.0.2.83")
}
