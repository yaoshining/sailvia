package localdns

import (
	"context"
	"net"

	"github.com/miekg/dns"
)

// ServeDNS is the fixture dispatch point for a TCP/UDP DNS listener. It
// doesn't bind ingress itself or manipulate firewall/core configuration.
func (m *Manager) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	// Catch accidental self-forwarding in fixtures even if the caller
	// supplied an ingress that was not known at Open time.
	if w.LocalAddr().String() == m.options.Fallback.String() {
		_ = w.WriteMsg(new(dns.Msg).SetRcode(q, dns.RcodeServerFailure))
		return
	}
	reply := m.resolve(w.RemoteAddr().Network(), q)
	if w.RemoteAddr().Network() == "udp" {
		size := dns.MinMsgSize
		if opt := q.IsEdns0(); opt != nil {
			size = min(4096, max(size, int(opt.UDPSize())))
		}
		reply.Truncate(size)
	}
	_ = w.WriteMsg(reply)
}

func (m *Manager) resolve(network string, q *dns.Msg) *dns.Msg {
	response := func(code int) *dns.Msg { return new(dns.Msg).SetRcode(q, code) }
	if q.Response || q.Opcode != dns.OpcodeQuery || q.Truncated || len(q.Question) != 1 ||
		(network != "udp" && network != "tcp") {
		return response(dns.RcodeFormatError)
	}
	question := q.Question[0]
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return response(dns.RcodeServerFailure)
	}
	addr, owned := m.routes[canonical(question.Name)]
	g := m.active
	if owned && question.Qclass == dns.ClassINET && question.Qtype == dns.TypeA && g != nil {
		g.readers.Add(1) // paired below; old generation won't stop during this exchange
	}
	m.mu.Unlock()
	if !owned {
		r, err := exchange(context.Background(), network, m.options.Fallback.String(), q)
		if err != nil {
			return response(dns.RcodeServerFailure)
		}
		return r
	}
	if question.Qclass != dns.ClassINET {
		return response(dns.RcodeRefused) // never send a managed name to fallback
	}
	r := response(dns.RcodeSuccess)
	r.Authoritative = true
	if question.Qtype != dns.TypeA {
		return r // no AAAA/HTTPS/SVCB answer or public hints; no negative TTL
	}
	if g == nil {
		return response(dns.RcodeServerFailure)
	}
	defer g.readers.Done()
	// Keep client metadata, extra questions, and EDNS options out of the
	// private resolver. Emit only the validated owner and address with TTL 0.
	aQuery := new(dns.Msg).SetQuestion(question.Name, dns.TypeA)
	if g.checkA(context.Background(), network, aQuery, addr) != nil {
		return response(dns.RcodeServerFailure)
	}
	r.Answer = []dns.RR{&dns.A{
		Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeA, Class: dns.ClassINET},
		A:   net.IP(addr.AsSlice()),
	}}
	return r
}
