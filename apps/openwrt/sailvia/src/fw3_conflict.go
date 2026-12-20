package main

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

var legacyChainName = regexp.MustCompile(`^[A-Za-z0-9_.:+-]{1,32}$`)

type legacyRule struct {
	match, args []string
	target      string
}

// iptables-save quotes and escapes argument values. Never interpret its output
// as shell code or search for targets inside comments or log prefixes.
func legacyWords(s string) []string {
	var out []string
	var word strings.Builder
	quoted, escape, started := false, false, false
	for _, r := range s {
		switch {
		case escape:
			word.WriteRune(r)
			escape = false
		case r == '\\':
			escape, started = true, true
		case r == '"':
			quoted, started = !quoted, true
		case !quoted && (r == ' ' || r == '\t'):
			if started {
				out = append(out, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if started {
		out = append(out, word.String())
	}
	return out
}

func legacyGraph(dump string) map[string]map[string][]legacyRule {
	graph := map[string]map[string][]legacyRule{}
	var chains map[string][]legacyRule
	for line := range strings.SplitSeq(dump, "\n") {
		switch {
		case strings.HasPrefix(line, "*"):
			chains = map[string][]legacyRule{}
			graph[line[1:]] = chains
		case line == "COMMIT":
			chains = nil
		case chains != nil && strings.HasPrefix(line, "-A "):
			words := legacyWords(line)
			for i := 2; i+1 < len(words); i++ {
				switch words[i] {
				case "--comment", "--log-prefix":
					i++
				case "-j", "--jump", "-g", "--goto":
					chains[words[1]] = append(chains[words[1]], legacyRule{words[2:i], words[i+2:], words[i+1]})
					i = len(words)
				}
			}
		}
	}
	return graph
}

type portInterval struct{ lo, hi int }

func legacyPorts(value string) ([]portInterval, bool) {
	var result []portInterval
	for item := range strings.SplitSeq(value, ",") {
		lo, hi, multiple := strings.Cut(item, ":")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 || a > 65535 {
			return nil, false
		}
		b := a
		if multiple {
			b, err = strconv.Atoi(hi)
			if err != nil || b < a || b > 65535 {
				return nil, false
			}
		}
		result = append(result, portInterval{a, b})
	}
	return result, true
}

func restrictPorts(ports, other []portInterval, negate bool) []portInterval {
	var result []portInterval
	if !negate {
		for _, x := range ports {
			for _, y := range other {
				if lo, hi := max(x.lo, y.lo), min(x.hi, y.hi); lo <= hi {
					result = append(result, portInterval{lo, hi})
				}
			}
		}
		return result
	}
	for _, y := range other {
		result = nil
		for _, x := range ports {
			if x.lo < y.lo {
				result = append(result, portInterval{x.lo, min(x.hi, y.lo-1)})
			}
			if x.hi > y.hi {
				result = append(result, portInterval{max(x.lo, y.hi+1), x.hi})
			}
		}
		ports = result
	}
	return ports
}

type legacyPacket struct {
	device          netip.Addr
	iface, proto    string
	router, reverse bool
	ports           []portInterval
}

func (p legacyPacket) narrow(match []string) legacyPacket {
	negate := false
	for i := 0; i < len(match); i++ {
		opt := match[i]
		if opt == "!" {
			negate = true
			continue
		}
		not := negate
		negate = false
		if i+1 == len(match) {
			break
		}
		v := match[i+1]
		known, equal := false, false
		switch opt {
		case "-m", "--match", "--comment", "--log-prefix":
			i++
		case "-p", "--protocol":
			i++
			switch v {
			case "all", "0":
				known, equal = true, true
			case "tcp", "6", "udp", "17", "icmp", "1":
				known, equal = true, v == p.proto || (v == "6" && p.proto == "tcp") || (v == "17" && p.proto == "udp")
			}
		case "-s", "--source", "-d", "--destination":
			i++
			src := opt == "-s" || opt == "--source"
			if !p.router && p.device.IsValid() && src != p.reverse {
				if cidr, err := netip.ParsePrefix(v); err == nil {
					known, equal = true, cidr.Contains(p.device)
				} else if addr, err := netip.ParseAddr(v); err == nil {
					known, equal = true, addr == p.device
				}
			}
		case "-i", "--in-interface", "-o", "--out-interface":
			i++
			input := opt == "-i" || opt == "--in-interface"
			if !p.router && p.iface != "" && input != p.reverse {
				known, equal = true, v == p.iface || (strings.HasSuffix(v, "+") && strings.HasPrefix(p.iface, strings.TrimSuffix(v, "+")))
			}
		case "--dport", "--destination-port", "--dports", "--destination-ports", "--sport", "--source-port", "--sports", "--source-ports":
			i++
			dst := strings.HasPrefix(opt, "--d")
			if dst != p.reverse {
				if ports, ok := legacyPorts(v); ok {
					p.ports = restrictPorts(p.ports, ports, not)
				}
			}
		}
		if known && equal == not {
			p.ports = nil
			break
		}
	}
	return p
}

func legacyReservedMark(r legacyRule) bool {
	if r.target != "MARK" && r.target != "CONNMARK" {
		return false
	}
	bits := uint64(0x60000000)
	for i, opt := range r.args {
		switch opt {
		case "--restore-mark", "--save-mark":
			// Explicit masks which do not touch our bits are compatible.
			masks := 0
			for j, key := range r.args {
				if (key == "--nfmask" || key == "--ctmask" || key == "--mask") && j+1 < len(r.args) {
					mask, err := strconv.ParseUint(r.args[j+1], 0, 32)
					if err != nil || mask&bits != 0 {
						return true
					}
					if key == "--mask" {
						masks += 2
					} else {
						masks++
					}
				}
			}
			return masks < 2
		case "--set-mark", "--set-xmark", "--and-mark", "--or-mark", "--xor-mark":
			if i+1 == len(r.args) {
				return true
			}
			value, maskText, masked := strings.Cut(r.args[i+1], "/")
			val, err := strconv.ParseUint(value, 0, 32)
			if err != nil {
				return true
			}
			if opt == "--and-mark" {
				return val&bits != bits
			}
			if val&bits != 0 {
				return true
			}
			if opt == "--or-mark" || opt == "--xor-mark" {
				return false
			}
			if !masked {
				return true
			}
			mask, err := strconv.ParseUint(maskText, 0, 32)
			return err != nil || mask&bits != 0
		}
	}
	return true
}

// Walk only chains reachable from the hooks that can intercept this ingress.
// Unknown matches are treated as potentially matching, never as exclusions.
func legacyScopeConflict(dump string, lan scope, owned bool) error {
	graph := legacyGraph(dump)
	for _, check := range []struct {
		table, hook     string
		router, reverse bool
	}{
		{"mangle", "PREROUTING", false, false}, {"nat", "PREROUTING", false, false},
		{"filter", "FORWARD", false, false}, {"filter", "FORWARD", false, true},
		{"mangle", "OUTPUT", true, false}, {"nat", "OUTPUT", true, false},
	} {
		if check.router && !lan.router {
			continue
		}
		chains := graph[check.table]
		dev, _ := netip.ParseAddr(lan.device)
		for _, proto := range []string{"tcp", "udp"} {
			p := legacyPacket{device: dev, iface: lan.iface, proto: proto, router: check.router, reverse: check.reverse, ports: []portInterval{{0, 65535}}}
			if proto == "tcp" && lan.ports.TCP != "" {
				if scopePorts, ok := legacyPorts(lan.ports.TCP); ok {
					p.ports = scopePorts
				}
			}
			if ports := lan.udpBypass(check.router); proto == "udp" && ports != "" {
				if bypass, ok := legacyPorts(ports); ok {
					p.ports = restrictPorts(p.ports, bypass, true)
				}
			}
			if check.router {
				p.ports = restrictPorts(p.ports, []portInterval{{53, 53}}, true)
			} else {
				p.ports = append(p.ports, portInterval{53, 53})
			}
			budget := 24000
			var walk func(string, legacyPacket, int) error
			walk = func(chain string, packet legacyPacket, depth int) error {
				if depth > 32 || budget < 0 {
					return fmt.Errorf("无法确认 fw3 %s/%s 的链引用", check.table, check.hook)
				}
				for _, r := range chains[chain] {
					budget--
					if budget < 0 {
						return fmt.Errorf("无法确认 fw3 %s/%s 的链引用", check.table, check.hook)
					}
					if owned && (r.target == "SVL_TPROXY" || r.target == "SVL_DNS" || r.target == "SVL_OUTPUT" || r.target == "SVL_INPUT") {
						continue
					}
					next := packet.narrow(r.match)
					if len(next.ports) == 0 {
						continue
					}
					conflict := r.target == "TPROXY" || r.target == "REDIRECT" || r.target == "FLOWOFFLOAD" || legacyReservedMark(r)
					if r.target == "DNAT" && len(restrictPorts(next.ports, []portInterval{{53, 53}}, false)) > 0 {
						conflict = true
					}
					if conflict {
						label := chain
						if !legacyChainName.MatchString(label) {
							label = "自定义链"
						}
						return fmt.Errorf("fw3 %s/%s → %s：%s 规则可能影响所选接管范围", check.table, check.hook, label, r.target)
					}
					if _, ok := chains[r.target]; ok {
						if err := walk(r.target, next, depth+1); err != nil {
							return err
						}
					}
					if len(r.match) == 0 && (r.target == "RETURN" || r.target == "ACCEPT" || r.target == "DROP" || r.target == "REJECT") {
						break
					}
				}
				return nil
			}
			if err := walk(check.hook, p, 0); err != nil {
				return err
			}
		}
	}
	return nil
}
