package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// This test needs a fresh, disposable Linux network namespace. Child
// namespaces are anchored by a process, not by host /run/netns mounts.
func TestPrivateTunnelKernelFirewall(t *testing.T) {
	if os.Getenv("SAILVIA_TEST_PRIVATE_NETNS") != "1" {
		t.Skip("requires disposable Linux network namespaces and iptables-legacy")
	}
	query := func(name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := query(name, args...)
		if err != nil {
			t.Fatalf("%s %v: %v (%s)", name, args, err, out)
		}
		return out
	}
	if links := run("ip", "-o", "link", "show"); !strings.HasPrefix(links, "1: lo:") || strings.Contains(links, "\n") ||
		run("ip", "-4", "route", "show", "table", "main") != "" {
		t.Fatal("refusing to run outside an empty outer network namespace")
	}
	version := run("iptables", "-V")
	if !strings.Contains(version, "(legacy)") {
		t.Fatalf("select iptables-legacy through a temporary PATH; got %s", version)
	}
	t.Log(version)
	run("sysctl", "-qw", "net.ipv4.ip_forward=1", "net.ipv4.conf.default.forwarding=1",
		"net.ipv4.conf.all.rp_filter=0", "net.ipv4.conf.default.rp_filter=0")
	launch := func(name string, args ...string) (*bufio.Scanner, func(), func()) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		cmd := exec.CommandContext(ctx, name, args...)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		start := func() { _ = stdin.Close() } // EOF starts the receive deadline.
		return bufio.NewScanner(stdout), start, func() {
			defer cancel()
			start()
			if err := cmd.Wait(); err != nil {
				t.Errorf("%s %v: %v", name, args, err)
			}
		}
	}
	wire := func(iface, router, client string) string {
		t.Helper()
		// unshare execs the shell without forking. After the handshake its PID
		// belongs to the new namespace and stays alive until test cleanup.
		anchor := exec.Command("unshare", "-n", "sh", "-ec", "printf 'ready\\n'; exec sleep 120")
		stdout, err := anchor.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		anchor.Stderr = os.Stderr
		if err := anchor.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = anchor.Process.Kill(); _ = anchor.Wait() })
		cutoff := time.AfterFunc(5*time.Second, func() { _ = stdout.Close() })
		ready := bufio.NewScanner(stdout)
		ok := ready.Scan() && ready.Text() == "ready"
		cutoff.Stop()
		if !ok {
			t.Fatal("could not start child netns")
		}
		pid := strconv.Itoa(anchor.Process.Pid)
		run("ip", "link", "add", iface, "type", "veth", "peer", "name", "edge", "netns", pid)
		run("ip", "addr", "add", router, "dev", iface)
		run("ip", "link", "set", iface, "up")
		run("nsenter", "-t", pid, "-n", "ip", "addr", "add", client, "dev", "edge")
		run("nsenter", "-t", pid, "-n", "ip", "link", "set", "edge", "up")
		return pid
	}
	inIP := func(pid string, args ...string) string {
		return run("nsenter", append([]string{"-t", pid, "-n", "ip"}, args...)...)
	}
	const peer = "100.80.20.5"
	const masq = "100.80.20.1"
	const selected = "192.168.100.137"
	const notSelected = "192.168.100.138"
	const routed = "192.168.3.12"
	lanNS := wire("br-lan", "192.168.100.1/24", selected+"/24")
	guestNS := wire("br-guest", "198.51.100.1/24", "198.51.100.2/24")
	tailNS := wire(tailscaleDevice, masq+"/32", peer+"/24")
	wanNS := wire("wan-test", "203.0.113.1/24", "203.0.113.2/24")
	inIP(lanNS, "addr", "add", notSelected+"/32", "dev", "edge")
	inIP(lanNS, "addr", "add", routed+"/32", "dev", "edge")
	inIP(guestNS, "addr", "add", selected+"/32", "dev", "edge")
	inIP(wanNS, "addr", "add", peer+"/32", "dev", "edge")
	inIP(lanNS, "route", "add", "default", "via", "192.168.100.1")
	inIP(guestNS, "route", "add", "default", "via", "198.51.100.1")
	// Unlike the SNAT source, unmodified LAN sources are off-link at both
	// sinks. Give them a reverse FIB path, including under inherited rp_filter.
	inIP(tailNS, "route", "add", "192.168.100.0/24", "via", masq, "dev", "edge")
	inIP(wanNS, "route", "add", "192.168.100.0/24", "via", "203.0.113.1", "dev", "edge")
	if got := run("sysctl", "-n", "net.ipv4.ip_forward", "net.ipv4.conf.all.rp_filter"); got != "1\n0" {
		t.Fatalf("router fixture needs ip_forward=1 and all.rp_filter=0; got %q", got)
	}
	for _, iface := range []string{"br-lan", "br-guest", tailscaleDevice, "wan-test"} {
		if got := run("sysctl", "-n", "net.ipv4.conf."+iface+".forwarding", "net.ipv4.conf."+iface+".rp_filter"); got != "1\n0" {
			t.Fatalf("router fixture %s needs forwarding=1 and rp_filter=0; got %q", iface, got)
		}
	}
	run("ip", "route", "add", "default", "via", "203.0.113.2", "dev", "wan-test")
	run("ip", "route", "add", "192.168.3.0/24", "via", selected, "dev", "br-lan")
	run("ip", "route", "add", "100.64.0.0/10", "dev", tailscaleDevice, "src", masq, "table", "52")
	// A pre-existing, unrelated rule already routes guest traffic to the
	// same peer. Prove Sailvia neither captures it nor rewrites its source.
	run("ip", "route", "add", peer+"/32", "dev", tailscaleDevice, "table", "53")
	run("ip", "rule", "add", "pref", "6000", "iif", "br-guest", "lookup", "53")
	originalPolicy := run("ip", "-4", "rule", "show")
	run("iptables", "-N", "OTHER_FORWARD")
	run("iptables", "-A", "FORWARD", "-j", "OTHER_FORWARD")
	run("iptables", "-A", "OTHER_FORWARD", "-j", "RETURN")
	const sentinel = "-A OTHER_FORWARD -j RETURN"
	if !strings.Contains(run("iptables-save"), sentinel) {
		t.Fatal("iptables-save did not see the legacy fixture chain; check the test PATH")
	}

	const receiver = `import socket, sys
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind((sys.argv[1], 43001))
print('ready', flush=True)
sys.stdin.read()
s.settimeout(2.0)
try:
    data, remote = s.recvfrom(2048)
    if data != sys.argv[3].encode():
        raise SystemExit(f'unexpected datagram: {data!r}, want {sys.argv[3]!r}')
    if sys.argv[2] == 'true':
        s.sendto(data, remote)
    print(remote[0], flush=True)
except TimeoutError:
    print('-', flush=True)`
	const sender = `import socket, sys
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind((sys.argv[1], int(sys.argv[3])))
s.settimeout(2.0)
payload = sys.argv[5].encode()
s.sendto(payload, (sys.argv[2], 43001))
if sys.argv[4] == 'true':
    reply = s.recvfrom(2048)
    if reply != (payload, (sys.argv[2], 43001)):
        raise SystemExit(f'unexpected echo: {reply!r}')`
	diagnose := func(from, src string) {
		t.Helper()
		log := func(label, name string, args ...string) {
			out, err := query(name, args...)
			t.Logf("%s (%v):\n%s", label, err, out)
		}
		in := func(label, pid, name string, args ...string) {
			log(label, "nsenter", append([]string{"-t", pid, "-n", name}, args...)...)
		}
		ingress := "br-lan"
		if from == guestNS {
			ingress = "br-guest"
		}
		in("sender address", from, "ip", "-br", "-4", "addr", "show", "dev", "edge")
		in("sender FIB", from, "ip", "-4", "route", "get", peer, "from", src)
		log("router links", "ip", "-s", "link", "show")
		log("router neighbors", "ip", "-4", "neigh", "show")
		log("router RPDB", "ip", "-4", "rule", "show")
		log("router FIB (unmarked)", "ip", "-4", "route", "get", peer, "from", src, "iif", ingress)
		log("router FIB (marked)", "ip", "-4", "route", "get", peer, "from", src, "iif", ingress, "mark", privateMark)
		log("legacy rule counters", "iptables-save", "-c")
		for _, sink := range []struct{ name, pid string }{{"tail", tailNS}, {"WAN", wanNS}} {
			in(sink.name+" address", sink.pid, "ip", "-br", "-4", "addr", "show", "dev", "edge")
			in(sink.name+" reverse FIB", sink.pid, "ip", "-4", "route", "get", src, "from", peer)
			in(sink.name+" rp_filter", sink.pid, "sysctl", "net.ipv4.conf.all.rp_filter", "net.ipv4.conf.edge.rp_filter")
			in(sink.name+" receive counters", sink.pid, "nstat", "-asz", "TcpExtIPReversePathFilter", "IpInAddrErrors", "UdpInDatagrams")
		}
	}
	sequence := 0
	probe := func(from, src, port, wantTail, wantWAN string, roundTrip bool) bool {
		t.Helper()
		sequence++
		payload := "probe-" + strconv.Itoa(sequence)
		listen := func(ns string, echo bool) (*bufio.Scanner, func(), func()) {
			scan, start, wait := launch("nsenter", "-t", ns, "-n", "python3", "-c", receiver, peer, strconv.FormatBool(echo), payload)
			if !scan.Scan() || scan.Text() != "ready" {
				wait()
				t.Fatal("receiver could not bind in the requested namespace")
			}
			return scan, start, wait
		}
		tail, startTail, waitTail := listen(tailNS, roundTrip)
		defer waitTail()
		wan, startWAN, waitWAN := listen(wanNS, false)
		defer waitWAN()
		startTail()
		startWAN()
		ok := true
		if out, err := query("nsenter", "-t", from, "-n", "python3", "-c", sender, src, peer, port, strconv.FormatBool(roundTrip), payload); err != nil {
			t.Errorf("sender %s:%s: %v (%s)", src, port, err, out)
			ok = false
		}
		for _, target := range []struct {
			where, want string
			scan        *bufio.Scanner
		}{{"tail", wantTail, tail}, {"WAN", wantWAN, wan}} {
			if !target.scan.Scan() || target.scan.Text() != target.want {
				t.Errorf("%s from %s:%s: received %q, want %q", target.where, src, port, target.scan.Text(), target.want)
				ok = false
			}
		}
		if !ok {
			diagnose(from, src)
		}
		return ok
	}
	// Verify both un-NATed paths before installing any Sailvia policy. Use
	// distinct ports so these controls do not seed the tested conntrack tuple.
	guestOK := probe(guestNS, selected, "40991", selected, "-", false)
	wanOK := probe(lanNS, notSelected, "40992", "-", notSelected, false)
	if !guestOK || !wanOK {
		t.Fatal("fixture failed un-NATed positive controls before Sailvia was installed")
	}
	t.Log("fixture controls received un-NATed UDP on guest → tail and LAN → WAN")

	lan := privateTestScope()
	lan.private.Sources = append(lan.private.Sources, testPrivateRule.From)
	rules, err := lan.private.rules()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "policy.json")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(stagePrivatePolicy(marker, rules))
	install := func(chain legacyChain, dryRun bool) error { return chain.restore(chain.install(lan), dryRun) }
	for _, chain := range privateChains {
		check(install(chain, false))
	}
	dump := func() (string, error) { return run("iptables-save"), nil }
	expected, err := privateFingerprints(run("iptables-save"))
	check(err)
	check(openPrivatePolicy(marker, rules))
	remove := func(chain legacyChain) {
		t.Helper()
		check(chain.restore(fmt.Sprintf("*%s\n-D %s\n-F %s\n-X %s\nCOMMIT\n", chain.table, chain.jump(), chain.name, chain.name), false))
	}
	probe(lanNS, selected, "41001", masq, "-", true)
	probe(lanNS, routed, "41001", masq, "-", true)
	probe(guestNS, selected, "41001", selected, "-", false) // same original five-tuple
	probe(lanNS, notSelected, "41001", "-", notSelected, false)

	// The egress guard also catches a wrong, more-specific live table-52
	// route while the owned rules are present.
	run("ip", "route", "add", peer+"/32", "via", "203.0.113.2", "dev", "wan-test", "table", "52")
	probe(lanNS, selected, "41002", "-", "-", false)
	run("ip", "route", "del", peer+"/32", "table", "52")

	// Simulate an owned-chain flush during reload, not a global fw3 reload.
	for _, chain := range privateChains {
		remove(chain)
	}
	probe(lanNS, selected, "41001", "-", "-", false) // before userspace notices; old conntrack still exists
	probe(lanNS, selected, "41002", "-", "-", false) // first packet is also blocked
	probe(lanNS, notSelected, "41002", "-", notSelected, false)
	check(closePrivatePolicy(marker))
	check(repairPrivateChains(expected, dump, install))
	probe(lanNS, selected, "41002", "-", "-", false) // verified chains alone do not open the gate
	check(openPrivatePolicy(marker, rules))
	probe(lanNS, selected, "41002", masq, "-", true)

	remove(privateSNAT)
	check(closePrivatePolicy(marker))
	check(repairPrivateChains(expected, dump, install))
	check(openPrivatePolicy(marker, rules))
	probe(lanNS, selected, "41003", masq, "-", true)
	run("ip", "route", "del", "100.64.0.0/10", "table", "52")
	probe(lanNS, selected, "41004", "-", "-", false)
	check(closePrivatePolicy(marker))
	for _, chain := range privateChains {
		remove(chain)
	}
	check(removePrivatePolicy(marker))
	probe(lanNS, selected, "41005", "-", selected, false)
	if run("ip", "-4", "rule", "show") != originalPolicy || !strings.Contains(run("iptables-save"), sentinel) {
		t.Fatal("changed unrelated firewall or policy rules")
	}
}
