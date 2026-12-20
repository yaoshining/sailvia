package main

import (
	"slices"
	"strings"
)

func (p PortScope) bypassesUDP443() bool {
	return slices.Contains(strings.Split(p.UDPBypass, ","), "443")
}

// Only the LAN ingress can opt out of the existing UDP/443 bypass. OUTPUT
// uses the original port scope even when router-originated capture is enabled.
func (s scope) udpBypass(router bool) string {
	ports := s.ports.UDPBypass
	if !router && s.openAIQUIC {
		return strings.Join(slices.DeleteFunc(strings.Split(ports, ","), func(p string) bool { return p == "443" }), ",")
	}
	return ports
}

func openAIQUICMatch(r Rule, value string) bool {
	if r.Network == "tcp" || (r.Protocol != "" && !slices.Contains(strings.Fields(r.Protocol), "quic")) {
		return false
	}
	switch r.Kind {
	case "GEOSITE":
		return value == "openai"
	case "DOMAIN", "DOMAIN-SUFFIX":
		for _, root := range []string{"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com"} {
			if value == root || strings.HasSuffix(value, "."+root) {
				return true
			}
		}
	}
	return false
}

func scopedQUICRule(device, hostMatch, target string) string {
	expr := "AND,((SRC-IP-CIDR," + device + "/32),(IN-TYPE,TPROXY),(NETWORK,UDP),(DST-PORT,443)"
	if hostMatch != "" {
		expr += ",(SNIFF-PROTOCOL,quic),(" + hostMatch + ")"
	}
	return expr + ")," + target
}
