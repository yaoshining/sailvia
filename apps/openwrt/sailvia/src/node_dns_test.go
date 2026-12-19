package main

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNodeDNSPolicyValidation(t *testing.T) {
	const suffix = "+.nodes.example.test"
	cfg := Settings{Default: "proxy", Selected: "Lab", DNS: &DNSSettings{
		Direct: "192.0.2.53", Remote: "https://resolver.example.test/dns-query", ViaProxy: true,
		DirectFor: []string{suffix}, NodeResolvers: []NodeDNSPolicy{
			{suffix, "127.0.0.1:15380"}, {"EXACT.nodes.example.test", "198.51.100.53"},
		},
	}}
	nodes := []map[string]any{{"name": "Lab", "type": "socks5", "server": "exact.nodes.example.test", "port": 1080}}
	out, err := buildConfig(cfg, nodes, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	dns := out["dns"].(map[string]any)
	if !reflect.DeepEqual(dns["proxy-server-nameserver-policy"], map[string]string{
		suffix: "udp://127.0.0.1:15380", "exact.nodes.example.test": "udp://198.51.100.53:53",
	}) || !reflect.DeepEqual(dns["nameserver-policy"], map[string]string{suffix: "192.0.2.53"}) {
		t.Fatalf("node policy and business policy are not independent: %v", dns)
	}
	for _, k := range []string{"default-nameserver", "proxy-server-nameserver", "direct-nameserver"} {
		if !reflect.DeepEqual(dns[k], []string{"192.0.2.53"}) {
			t.Fatalf("changed resolver fallback: %s", k)
		}
	}
	if !reflect.DeepEqual(dns["nameserver"], []string{"https://resolver.example.test/dns-query#Sailvia%20Proxy"}) || dns["ipv6"] != false {
		t.Fatal("business DNS or IPv4-only policy changed")
	}
	for _, v := range []string{"system", "udp://127.0.0.1:15380", "https://resolver.example.test/dns-query#proxy", "127.0.0.1:17891", "127.0.0.1:17892", "[::1]:53", "255.255.255.255", "127.0.0.1:0", "resolver.example.test"} {
		if err := configureNodeDNS(map[string]any{}, []NodeDNSPolicy{{suffix, v}}); err == nil {
			t.Fatalf("accepted unsafe node resolver %q", v)
		}
	}
	for _, v := range []string{"geosite:cn", "*.nodes.example.test", "192.0.2.9", "", "not-a-domain"} {
		if err := configureNodeDNS(map[string]any{}, []NodeDNSPolicy{{v, "192.0.2.53"}}); err == nil {
			t.Fatalf("accepted invalid node selector %q", v)
		}
	}
	if err := configureNodeDNS(map[string]any{}, []NodeDNSPolicy{{suffix, "192.0.2.53"}, {strings.ToUpper(suffix), "198.51.100.53"}}); err == nil {
		t.Fatal("accepted a duplicate DNS selector")
	}
}

func nodeDNSQuery(host string, qtype uint16) []byte {
	q := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(host, ".") {
		q = append(append(q, byte(len(label))), label...)
	}
	return binary.BigEndian.AppendUint16(append(q, 0, byte(qtype>>8), byte(qtype)), 1)
}

// Minimal authoritative UDP stub. It returns the same address for any A and
// NOERROR/NODATA for AAAA; it needs no external resolver or live node.
func nodeDNSServer(t *testing.T, address [4]byte) (string, <-chan string) {
	t.Helper()
	c, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	seen := make(chan string, 24)
	go func() {
		for {
			var b [4096]byte
			n, peer, err := c.ReadFrom(b[:])
			if err != nil {
				return
			}
			if n < 17 {
				continue
			}
			i, labels := 12, []string{}
			for i < n && b[i] > 0 && int(b[i]) < 64 && i+int(b[i]) < n {
				l := int(b[i])
				labels = append(labels, string(b[i+1:i+1+l]))
				i += l + 1
			}
			if i+5 > n || b[i] != 0 {
				continue
			}
			select {
			case seen <- strings.Join(labels, "."):
			default:
			}
			a := append([]byte(nil), b[:i+5]...)
			a[2], a[3] = 0x81, 0x80
			clear(a[6:12])
			if binary.BigEndian.Uint16(b[i+1:i+3]) == 1 {
				a[7] = 1
				a = append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 30, 0, 4)
				a = append(a, address[:]...)
			}
			_, _ = c.WriteTo(a, peer)
		}
	}()
	return c.LocalAddr().String(), seen
}

func TestNodeDNSPolicyCore(t *testing.T) {
	core := os.Getenv("TEST_MIHOMO")
	if core == "" {
		t.Skip("set TEST_MIHOMO to test the actual core resolver and outbound dial")
	}
	const host = "one.nodes.example.test"
	wrong, fallback := nodeDNSServer(t, [4]byte{192, 0, 2, 5})
	broad, broadSeen := nodeDNSServer(t, [4]byte{192, 0, 2, 6})
	policy, policySeen := nodeDNSServer(t, [4]byte{127, 0, 0, 1})
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	socks := func() string {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		defer l.Close()
		return l.Addr().String()
	}()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dnsAddr := udp.LocalAddr().String()
	_ = udp.Close()
	dir := t.TempDir()
	cfg, err := buildConfig(Settings{Default: "proxy", Selected: "Lab", DNS: &DNSSettings{Direct: wrong,
		NodeResolvers: []NodeDNSPolicy{{"+.nodes.example.test", broad}, {host, policy}},
	}}, []map[string]any{{"name": "Lab", "type": "socks5", "server": host, "port": server.Addr().(*net.TCPAddr).Port}}, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	delete(cfg, "tproxy-port")
	delete(cfg, "external-controller-unix")
	cfg["allow-lan"], cfg["bind-address"], cfg["socks-port"] = false, "127.0.0.1", mustPort(t, socks)
	cfg["dns"].(map[string]any)["listen"] = dnsAddr
	path := filepath.Join(dir, "config.json")
	if err := writeJSON(path, cfg); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command(core, "-t", "-d", dir, "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("synthetic config rejected: %v\n%s", err, b)
	}
	cmd := exec.Command(core, "-d", dir, "-f", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var front net.Conn
	for i := 0; i < 60; i++ {
		front, err = net.DialTimeout("tcp4", socks, 150*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal("SOCKS listener did not start")
	}
	defer front.Close()
	// Use the same hostname for a client DNS query: it must still go to the
	// ordinary resolver, not the node-specific one.
	wire := func(qtype uint16, answers uint16) {
		t.Helper()
		c, e := net.Dial("udp4", dnsAddr)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		q := nodeDNSQuery(host, qtype)
		_, _ = c.Write(q)
		var b [512]byte
		n, e := c.Read(b[:])
		if e != nil || n < 12 || b[3]&15 != 0 || binary.BigEndian.Uint16(b[6:8]) != answers {
			t.Fatalf("DNS query type %d did not return NOERROR with %d answers: %v", qtype, answers, e)
		}
		if qtype == 1 && !reflect.DeepEqual(b[n-4:n], []byte{192, 0, 2, 5}) {
			t.Fatal("node policy accidentally affected ordinary DNS")
		}
	}
	wire(1, 1)
	wire(28, 0)
	select {
	case name := <-fallback:
		if name != host {
			t.Fatal("ordinary DNS lookup did not occur")
		}
	default:
		t.Fatal("ordinary DNS never reached its resolver")
	}
	// Complete both SOCKS handshakes. The only reachable upstream listener
	// is on the IP returned by the separate node resolver.
	_ = front.SetDeadline(time.Now().Add(3 * time.Second))
	_ = server.(*net.TCPListener).SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = front.Write([]byte{5, 1, 0})
	var reply [2]byte
	if _, err = io.ReadFull(front, reply[:]); err != nil || reply != [2]byte{5, 0} {
		t.Fatal("local SOCKS greeting failed")
	}
	_, _ = front.Write([]byte{5, 1, 0, 1, 198, 51, 100, 9, 1, 187})
	conn, err := server.Accept()
	if err != nil {
		t.Fatal("proxy endpoint selected by node DNS never got a connection")
	}
	defer conn.Close()
	select {
	case name := <-policySeen:
		if name != host {
			t.Fatal("wrong hostname sent to node DNS policy")
		}
	default:
		t.Fatal("Mihomo connected but did not use the node DNS policy")
	}
	select {
	case <-broadSeen:
		t.Fatal("suffix policy overrode the exact hostname policy")
	default:
	}
}

func mustPort(t *testing.T, address string) int {
	t.Helper()
	a, err := net.ResolveTCPAddr("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	return a.Port
}
