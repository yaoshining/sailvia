package main

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/miekg/dns"
)

const dnsCaptureMarker = "local-dns-capture"

var dnsCoreFallback = netip.MustParseAddrPort("127.0.0.1:17893")

// Attachment is a root-only startup choice, not a live firewall/core update.
func captureDNSRequested(dir string) (bool, error) {
	info, err := os.Lstat(filepath.Join(dir, dnsCaptureMarker))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 0 {
		return false, errors.New("本地 DNS 接管标记必须是私有状态目录中的空文件 (0600)")
	}
	return true, nil
}

func checkCaptureDNSUpstreams(d *DNSSettings) error {
	if d == nil {
		return nil
	}
	reserved := func(port string) bool {
		switch port {
		case "17891", "17892", "17893", "15385", "15386":
			return true
		}
		return false
	}
	uses := func(addr string) bool {
		_, port, err := net.SplitHostPort(strings.TrimSpace(addr))
		return err == nil && reserved(port)
	}
	if uses(d.Direct) {
		return errors.New("直连 DNS 不能引用 Sailvia 内部端口")
	}
	for _, node := range d.NodeResolvers {
		if uses(node.Resolver) {
			return errors.New("节点 DNS 不能引用 Sailvia 内部端口")
		}
	}
	if u, err := url.Parse(d.Remote); err == nil && reserved(u.Port()) {
		return errors.New("远端 DoH 不能引用 Sailvia 内部端口")
	}
	return nil
}

func (s *service) preflightCaptureDNS(snapshot *Snapshot, lan scope) error {
	if !lan.dnsIPv4.IsValid() {
		return errors.New("本地 DNS 接管需要 LAN 接口恰好有一个已确认的 IPv4 地址")
	}
	if s.localDNS == nil || s.localDNS.manager == nil {
		return errors.New("本地 DNS 状态不可用；未接管客户端 DNS")
	}
	state := s.localDNS.manager.Snapshot()
	if state.Enabled {
		if _, err := checkLocalDNSRecords(s.localDNS.manager, localDNSReserved(State{Active: snapshot}), state.Records, true); err != nil {
			return err
		}
	}
	return checkCaptureDNSUpstreams(snapshot.Settings.DNS)
}

// REDIRECT delivers to the ingress interface's primary IPv4, not lo. This
// listener uses that single LAN address and the existing DNAT/connmark guard.
// The handler's source check is a second boundary if the guard is removed.
type captureDNSIngress struct {
	servers [2]*dns.Server
	failed  chan struct{}
}

func startCaptureDNS(lan scope, handler dns.Handler) (*captureDNSIngress, error) {
	addr := netip.AddrPortFrom(lan.dnsIPv4, 17892).String()
	tcp, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, errors.New("无法绑定接管 TCP DNS 端口 17892")
	}
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		_ = tcp.Close()
		return nil, errors.New("无法绑定接管 UDP DNS 端口 17892")
	}
	limit := make(chan struct{}, 128)
	front := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		var source netip.Addr
		switch a := w.RemoteAddr().(type) {
		case *net.UDPAddr:
			source = a.AddrPort().Addr().Unmap()
		case *net.TCPAddr:
			source = a.AddrPort().Addr().Unmap()
		}
		if source.String() != lan.device {
			return
		}
		select {
		case limit <- struct{}{}:
			defer func() { <-limit }()
			handler.ServeDNS(w, q)
		default:
			_ = w.WriteMsg(new(dns.Msg).SetRcode(q, dns.RcodeServerFailure))
		}
	})
	ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	done := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	ingress := &captureDNSIngress{
		failed: make(chan struct{}, 2),
		servers: [2]*dns.Server{
			{Listener: tcp, Handler: front, IdleTimeout: func() time.Duration { return 5 * time.Second }},
			{PacketConn: udp, Handler: front, UDPSize: 4096},
		},
	}
	for i, server := range ingress.servers {
		server.NotifyStartedFunc = func() { close(ready[i]) }
		go func() {
			_ = server.ActivateAndServe()
			ingress.failed <- struct{}{}
			close(done[i])
		}()
	}
	// Wait for both server startup outcomes so no listener can race cleanup.
	var failed bool
	for i := range ready {
		select {
		case <-ready[i]:
		case <-done[i]:
			failed = true
		}
	}
	if failed || len(ingress.failed) != 0 {
		_ = tcp.Close()
		_ = udp.Close()
		ingress.close()
		return nil, errors.New("接管 DNS 的 TCP/UDP 监听未通过启动检查")
	}
	return ingress, nil
}

func (i *captureDNSIngress) close() {
	if i != nil {
		for _, server := range i.servers {
			_ = server.Shutdown()
		}
	}
}
