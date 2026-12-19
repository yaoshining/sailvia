package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// DNSSettings is separate from traffic rules: an IP rule or a sniffed
// application protocol cannot classify a DNS question before resolution.
type DNSSettings struct {
	Direct        string          `json:"direct,omitempty"`
	Remote        string          `json:"remote,omitempty"`
	ViaProxy      bool            `json:"viaProxy,omitempty"`
	DirectFor     []string        `json:"directFor,omitempty"`
	Hosts         []string        `json:"hosts,omitempty"`
	Routes        []DNSRoute      `json:"routes,omitempty"`
	NodeResolvers []NodeDNSPolicy `json:"nodeResolvers,omitempty"`
}

// NodeDNSPolicy is independent of business DNS and proxy selection. Resolvers
// are numeric IPv4 UDP endpoints, so dialing one cannot require DNS bootstrap
// or use an outbound proxy whose server we are looking up.
type NodeDNSPolicy struct {
	Match    string `json:"match"`
	Resolver string `json:"resolver"`
}

// DNSRoute sends a matching query to the configured remote DoH through a
// specific node, independently of the default egress or transport sniffing.
type DNSRoute struct {
	Match string `json:"match"`
	Exit  string `json:"exit"`
}

type dnsPolicyEntry struct{ match, resolver string }

type orderedDNSPolicy []dnsPolicyEntry

func (p orderedDNSPolicy) MarshalJSON() ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, entry := range p {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(entry.match)
		value, _ := json.Marshal(entry.resolver)
		b.Write(key)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func dnsGeoMatch(value string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "geosite:")
}

func dnsSelector(raw string, geoDir string) (string, bool) {
	name := strings.ToLower(strings.TrimSpace(raw))
	if geo, ok := strings.CutPrefix(name, "geosite:"); ok {
		return name, geoName.MatchString(geo) && geoFileExists(geoDir, "geosite.dat")
	}
	return name, validRuleValue("DOMAIN", strings.TrimPrefix(name, "+."))
}

func httpsEndpoint(raw string) (*url.URL, bool) {
	u, err := subscriptionURL(raw)
	if err != nil || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return nil, false
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		return u, publicAddr(ip)
	}
	return u, len(host) <= 253 && strings.Contains(host, ".") && domainName.MatchString(host) && !strings.HasSuffix(host, ".local")
}

func directResolver(raw string) (string, bool) {
	if raw == "" || raw == "system" {
		return "system", true
	}
	addr, err := netip.ParseAddr(raw)
	if err == nil && addr.Is4() && !addr.IsUnspecified() && !addr.IsMulticast() {
		return addr.String(), true
	}
	host, port, err := net.SplitHostPort(raw)
	if err != nil {
		return "", false
	}
	addr, err = netip.ParseAddr(host)
	return "udp://" + raw, err == nil && addr.Is4() && !addr.IsUnspecified() && !addr.IsMulticast() && validNumber(port, 1, 65535)
}

func validNumber(raw string, min, max int) bool {
	i, err := strconv.Atoi(raw)
	return err == nil && i >= min && i <= max && raw == strconv.Itoa(i)
}

func nodeDNSEndpoint(raw string) (string, bool) {
	host, port := raw, "53"
	if strings.Contains(raw, ":") {
		var err error
		host, port, err = net.SplitHostPort(raw)
		if err != nil {
			return "", false
		}
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() || !(addr.IsGlobalUnicast() || addr.IsLoopback()) ||
		!validNumber(port, 1, 65535) || port == "17891" || port == "17892" {
		return "", false
	}
	return "udp://" + net.JoinHostPort(addr.String(), port), true
}

func configureNodeDNS(dns map[string]any, items []NodeDNSPolicy) error {
	if len(items) > 128 {
		return errors.New("最多设置 128 项节点服务器 DNS 策略")
	}
	policy := make(map[string]string, len(items))
	for i, r := range items {
		match := strings.ToLower(strings.TrimSpace(r.Match))
		domain := strings.TrimPrefix(match, "+.")
		if !strings.Contains(domain, ".") || !validRuleValue("DOMAIN", domain) || (net.ParseIP(domain) != nil) {
			return fmt.Errorf("节点服务器 DNS 第 %d 项须为完整域名或 +.域名", i+1)
		}
		if _, exists := policy[match]; exists {
			return fmt.Errorf("节点服务器 DNS 第 %d 项重复", i+1)
		}
		server, ok := nodeDNSEndpoint(strings.TrimSpace(r.Resolver))
		if !ok {
			return fmt.Errorf("节点服务器 DNS 第 %d 项须为独立的直连 IPv4 DNS 地址，不能引用代理或 Sailvia 内部端口", i+1)
		}
		policy[match] = server
	}
	if len(policy) != 0 {
		dns["proxy-server-nameserver-policy"] = policy
	}
	return nil
}

func configureDNS(cfg map[string]any, d *DNSSettings, hasProxy bool, nodes []string, geoDir string) error {
	if d == nil {
		return nil
	}
	direct, ok := directResolver(d.Direct)
	if !ok {
		return errors.New("直连 DNS 必须是 system、IPv4 或 IPv4:端口")
	}
	if len(d.Routes) > 256 || len(d.DirectFor) > 256-len(d.Routes) || len(d.Hosts) > 128 {
		return errors.New("最多设置 256 项 DNS 分流和 128 项静态解析")
	}
	dns := cfg["dns"].(map[string]any)
	dns["default-nameserver"] = []string{direct}
	dns["proxy-server-nameserver"] = []string{direct}
	dns["direct-nameserver"] = []string{direct}
	dns["nameserver"] = []string{direct}
	if err := configureNodeDNS(dns, d.NodeResolvers); err != nil {
		return err
	}
	var remote *url.URL
	if d.Remote != "" {
		var valid bool
		remote, valid = httpsEndpoint(d.Remote)
		if !valid || remote.Path == "" {
			return errors.New("远端 DNS 必须是无凭据、查询参数或片段的 HTTPS DoH 地址，并指定路径")
		}
		if d.ViaProxy && !hasProxy {
			return errors.New("DoH 经默认代理发送前，请先选择默认节点")
		}
		detour := "DIRECT"
		if d.ViaProxy {
			detour = group
		}
		remote.Fragment = detour
		dns["nameserver"] = []string{remote.String()}
	} else if d.ViaProxy || len(d.DirectFor) > 0 || len(d.Routes) > 0 {
		return errors.New("使用 DNS 分流前请填写远端 DoH")
	}
	policy := map[string]string{}
	ordered := orderedDNSPolicy{}
	add := func(raw, resolver string, index int) error {
		name, valid := dnsSelector(raw, geoDir)
		if !valid {
			return fmt.Errorf("DNS 分流第 %d 项须为有效域名、+.域名或本地 GeoSite 集合", index)
		}
		if _, exists := policy[name]; exists {
			return fmt.Errorf("DNS 分流第 %d 项重复", index)
		}
		policy[name] = resolver
		ordered = append(ordered, dnsPolicyEntry{name, resolver})
		return nil
	}
	for i, rule := range d.Routes {
		name, fixed := strings.CutPrefix(rule.Exit, "node:")
		if !fixed || name == "" || strings.ContainsAny(name, "&=,\r\n\x00") || !slices.Contains(nodes, name) {
			return fmt.Errorf("DNS 分流第 %d 项的固定出口不存在或名称不受支持", i+1)
		}
		resolver := *remote
		resolver.Fragment = name
		if err := add(rule.Match, resolver.String(), i+1); err != nil {
			return err
		}
	}
	for i, v := range d.DirectFor {
		if err := add(v, direct, len(d.Routes)+i+1); err != nil {
			return err
		}
	}
	if len(d.Routes) > 0 {
		dns["nameserver-policy"] = ordered
	} else if len(policy) > 0 {
		dns["nameserver-policy"] = policy
	}
	hosts := map[string][]string{}
	for i, entry := range d.Hosts {
		name, ip, found := strings.Cut(entry, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		addr, err := netip.ParseAddr(strings.TrimSpace(ip))
		if !found || !validRuleValue("DOMAIN", name) || err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() {
			return fmt.Errorf("静态解析第 %d 项须为 域名=IPv4", i+1)
		}
		if slices.Contains(hosts[name], addr.String()) {
			return fmt.Errorf("静态解析第 %d 项重复", i+1)
		}
		hosts[name] = append(hosts[name], addr.String())
	}
	if len(hosts) > 0 {
		cfg["hosts"] = hosts
		dns["use-hosts"] = true
	}
	return nil
}

func speedID(g SpeedGroup) string {
	h := sha256.Sum256([]byte(g.FeedID + "\x00" + g.Name))
	return fmt.Sprintf("%x", h[:12])
}

const speedPrefix = "Sailvia Test "

func (s *Snapshot) usesSpeed(id string) bool {
	ref := "test:" + id
	return s.Settings.Default == ref || slices.ContainsFunc(s.Settings.Rules, func(r Rule) bool {
		return r.Enabled && r.Exit == ref
	})
}

// Compile only groups actually used by this revision. A saved catalog or an
// unused empty group must not generate background probes.
func (s *Snapshot) speedTargets() (map[string]string, []map[string]any, error) {
	targets := map[string]string{}
	var groups []map[string]any
	wanted := map[string]bool{}
	if id, ok := strings.CutPrefix(s.Settings.Default, "test:"); ok {
		wanted[id] = true
	}
	for _, r := range s.Settings.Rules {
		if id, ok := strings.CutPrefix(r.Exit, "test:"); ok && r.Enabled {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		return targets, nil, nil
	}
	names := nodeNames(s.Nodes)
	for _, g := range s.Tests {
		id := speedID(g)
		if !wanted[id] {
			continue
		}
		endpoint, ok := httpsEndpoint(g.URL)
		if !ok || len(g.Members) == 0 || len(g.Members) > 128 {
			return nil, nil, errors.New("测速组为空、成员过多或测速地址无效")
		}
		interval, tolerance := g.Interval, g.Tolerance
		if interval == "" {
			interval = "300"
		}
		if tolerance == "" {
			tolerance = "50"
		}
		if !validNumber(interval, 30, 86400) || !validNumber(tolerance, 0, 10000) {
			return nil, nil, errors.New("测速组的间隔或容差无效")
		}
		seen := map[string]bool{}
		for _, member := range g.Members {
			if seen[member] || !slices.Contains(names, member) {
				return nil, nil, errors.New("测速组成员重复或不在当前节点目录中")
			}
			seen[member] = true
		}
		name := speedPrefix + id
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) || targets[id] != "" {
			return nil, nil, errors.New("测速组名称冲突")
		}
		targets[id] = name
		seconds, _ := strconv.Atoi(interval)
		ms, _ := strconv.Atoi(tolerance)
		groups = append(groups, map[string]any{"name": name, "type": "url-test", "proxies": g.Members,
			"url": endpoint.String(), "interval": seconds, "tolerance": ms, "lazy": true, "timeout": 5000})
	}
	if len(targets) != len(wanted) {
		return nil, nil, errors.New("所选测速组不存在")
	}
	return targets, groups, nil
}

// Enabled only in builds that bundle the pinned, patched Mihomo core.
var sniffProtocolRules = "off"

func supportsProtocolRules() bool { return sniffProtocolRules == "on" }

func protocolPayload(raw string) (string, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 || len(fields) > 3 {
		return "", false
	}
	seen := map[string]bool{}
	for _, field := range fields {
		if (field != "http" && field != "tls" && field != "quic") || seen[field] {
			return "", false
		}
		seen[field] = true
	}
	return strings.Join(fields, "/"), true
}

func (r Rule) conditions() []string {
	var parts []string
	switch r.Network {
	case "tcp", "udp":
		parts = append(parts, "NETWORK,"+r.Network)
	}
	if r.Inbound == "tproxy" {
		parts = append(parts, "IN-TYPE,TPROXY")
	}
	if protocol, ok := protocolPayload(r.Protocol); ok {
		parts = append(parts, "SNIFF-PROTOCOL,"+protocol)
	}
	return parts
}
