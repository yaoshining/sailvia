package localdns

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"github.com/miekg/dns"
)

// ServeDNS dispatches a validated single-question DNS request. Binding and
// enforcing the capture scope are the caller's responsibility.
func (m *Manager) ServeDNS(w dns.ResponseWriter, q *dns.Msg) {
	// Reject a listener accidentally configured on its own fallback.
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

type ProbeResult struct {
	Code string `json:"code"`
	IPv4 string `json:"ipv4,omitempty"`
}

// Probe accepts only the single requested IN question and never forwards it.
// REFUSED means no such enabled record exists; NODATA is NOERROR without data.
func (m *Manager) Probe(ctx context.Context, name, kind, network string) (ProbeResult, error) {
	name, valid := validName(name)
	if !valid || (network != "tcp" && network != "udp") {
		return ProbeResult{}, errors.New("invalid local DNS probe name or transport")
	}
	typ := dns.StringToType[strings.ToUpper(kind)]
	switch typ {
	case dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB:
	default:
		return ProbeResult{}, errors.New("unsupported local DNS probe type")
	}
	r := m.resolveRequest(ctx, network, new(dns.Msg).SetQuestion(dns.Fqdn(name), typ), false)
	out := ProbeResult{Code: dns.RcodeToString[r.Rcode]}
	if len(r.Answer) == 1 {
		out.IPv4 = r.Answer[0].(*dns.A).A.String()
	} else if r.Rcode == dns.RcodeSuccess {
		out.Code = "NODATA"
	}
	return out, nil
}

func (m *Manager) resolve(network string, q *dns.Msg) *dns.Msg {
	return m.resolveRequest(context.Background(), network, q, true)
}

func (m *Manager) resolveRequest(ctx context.Context, network string, q *dns.Msg, allowFallback bool) *dns.Msg {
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
		if !allowFallback || !m.options.Fallback.IsValid() {
			return response(dns.RcodeRefused)
		}
		// The core can legitimately wait on a remote DoH/selected exit;
		// the private dnsmasq health deadline is too short for that path.
		r, err := exchangeTimeout(ctx, network, m.options.Fallback.String(), q, 8*time.Second)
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
	if g.checkA(ctx, network, aQuery, addr) != nil {
		return response(dns.RcodeServerFailure)
	}
	r.Answer = []dns.RR{&dns.A{
		Hdr: dns.RR_Header{Name: question.Name, Rrtype: dns.TypeA, Class: dns.ClassINET},
		A:   net.IP(addr.AsSlice()),
	}}
	return r
}
