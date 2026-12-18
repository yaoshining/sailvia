package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	stateDir = "/etc/sailvia"
	runDir   = "/var/run/sailvia"
	group    = "Sailvia Proxy"
	core     = "/usr/libexec/sailvia/mihomo"
	maxInput = 4 << 20
)

type Rule struct {
	Kind    string `json:"kind"`
	Value   string `json:"value"`
	Exit    string `json:"exit"`
	Enabled bool   `json:"enabled"`
}

type Settings struct {
	Device   string `json:"device"`
	Default  string `json:"default"`
	Rules    []Rule `json:"rules"`
	Selected string `json:"selected"`
}

type Subscription struct {
	URL       string
	Nodes     []map[string]any
	Refreshed time.Time
}

type Snapshot struct {
	Revision uint64
	Settings Settings
	Nodes    []map[string]any
}

type State struct {
	PreferredNode string
	Subscription  Subscription
	Active        *Snapshot
	Previous      *Snapshot
	Enabled       bool
	Revision      uint64
}

var (
	domainName    = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$")
	geoName       = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,63}(@[a-z0-9][a-z0-9_-]{0,63})?$")
	reservedNodes = []string{"DIRECT", "REJECT", "REJECT-DROP", "COMPATIBLE", "PASS", "GLOBAL", group}
)

func readState(path string) (State, error) {
	var state State
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(data, &state)
}

func writeJSON(path string, value any) error {
	blob, err := json.Marshal(value)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".sailvia-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(blob); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func nodeNames(nodes []map[string]any) []string {
	names := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if name, ok := node["name"].(string); ok {
			names = append(names, name)
		}
	}
	return names
}

func validDevice(device string) bool {
	ip, err := netip.ParseAddr(device)
	return err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() &&
		!netip.MustParsePrefix("198.18.0.0/15").Contains(ip)
}

func outbound(exit string, hasProxy bool) (string, error) {
	switch {
	case exit == "direct":
		return "DIRECT", nil
	case exit == "proxy" && hasProxy:
		return group, nil
	case exit == "proxy":
		return "", errors.New("代理策略需要有效的订阅和出口节点")
	default:
		return "", errors.New("未知出口")
	}
}

func validRuleValue(kind, value string) bool {
	switch kind {
	case "DOMAIN", "DOMAIN-SUFFIX":
		return len(value) <= 253 && domainName.MatchString(value)
	case "SRC-IP-CIDR", "IP-CIDR":
		ip, err := netip.ParsePrefix(value)
		return err == nil && ip.Addr().Is4() && ip == ip.Masked()
	case "GEOSITE", "GEOIP":
		return geoName.MatchString(value) && (kind == "GEOSITE" || !strings.Contains(value, "@"))
	default:
		return false
	}
}

func buildConfig(settings Settings, nodes []map[string]any, geoDir, controller string) (map[string]any, error) {
	if len(settings.Rules) > 128 {
		return nil, errors.New("最多可以设置 128 条规则")
	}
	names := nodeNames(nodes)
	if settings.Selected != "" && !slices.Contains(names, settings.Selected) {
		return nil, errors.New("选定节点已不存在，请重新选择")
	}
	hasProxy := settings.Selected != ""
	fallback, err := outbound(settings.Default, hasProxy)
	if err != nil {
		return nil, fmt.Errorf("默认策略：%w", err)
	}
	rules := make([]string, 0, len(settings.Rules)+1)
	for i, rule := range settings.Rules {
		if !rule.Enabled {
			continue
		}
		value := strings.ToLower(strings.TrimSpace(rule.Value))
		if rule.Kind == "SRC-IP-CIDR" {
			if addr, err := netip.ParseAddr(value); err == nil && addr.Is4() {
				value = netip.PrefixFrom(addr, 32).String()
			}
		}
		if !validRuleValue(rule.Kind, value) {
			return nil, fmt.Errorf("第 %d 条规则的类型或匹配值无效", i+1)
		}
		target, err := outbound(rule.Exit, hasProxy)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条规则：%w", i+1, err)
		}
		if rule.Kind == "GEOSITE" || (rule.Kind == "GEOIP" && value != "lan") {
			file := map[string]string{"GEOIP": "geoip.dat", "GEOSITE": "geosite.dat"}[rule.Kind]
			info, err := os.Stat(filepath.Join(geoDir, file))
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				return nil, fmt.Errorf("第 %d 条规则缺少 %s", i+1, file)
			}
		}
		rules = append(rules, rule.Kind+","+value+","+target)
	}
	rules = append(rules, "MATCH,"+fallback)
	cfg := map[string]any{
		"mode": "rule", "log-level": "silent", "allow-lan": true,
		"bind-address": "*", "ipv6": false, "tproxy-port": 17891,
		"external-controller-unix": controller,
		"profile":                  map[string]bool{"store-selected": false, "store-fake-ip": false},
		"geodata-mode":             true, "geo-auto-update": false,
		"dns": map[string]any{
			"enable": true, "listen": "0.0.0.0:17892", "ipv6": false,
			"enhanced-mode": "redir-host",
			"nameserver":    []string{"system"},
		},
		"sniffer": map[string]any{
			"enable": true, "force-dns-mapping": true, "parse-pure-ip": true,
			"override-destination": false,
			"sniff":                map[string]any{"HTTP": map[string]any{"ports": []int{80, 8080}}, "TLS": map[string]any{"ports": []int{443, 8443}}, "QUIC": map[string]any{"ports": []int{443, 8443}}},
		},
		"proxies": nodes, "rules": rules,
	}
	if len(names) > 0 {
		if hasProxy {
			// A fresh core uses the first listed option. No stale Mihomo selection cache.
			names = append([]string{settings.Selected}, slices.DeleteFunc(names, func(name string) bool { return name == settings.Selected })...)
		}
		cfg["proxy-groups"] = []map[string]any{{"name": group, "type": "select", "proxies": names}}
	}
	return cfg, nil
}

// Only flat, explicitly supported Clash outbound nodes cross the trust boundary.
// Locally generated settings own listeners, DNS, rules, groups and provider paths.
var nodeFields = strings.Fields("name type server port username password cipher uuid alterId alter-id security tls udp sni servername skip-cert-verify network alpn flow client-fingerprint fingerprint plugin plugin-opts ws-opts grpc-opts h2-opts http-opts reality-opts obfs obfs-password up down ip-version smux")
var supportedTypes = strings.Fields("ss vmess vless trojan socks5 http hysteria2")

func parseNodes(blob []byte) ([]map[string]any, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(blob))
	var doc, extra yaml.Node
	if decoder.Decode(&doc) != nil || decoder.Decode(&extra) != io.EOF || len(doc.Content) != 1 {
		return nil, errors.New("订阅不是单个有效的 Clash YAML 文档")
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("订阅缺少 proxies 节点列表")
	}
	var list *yaml.Node
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == "proxies" {
			if list != nil {
				return nil, errors.New("订阅包含重复的 proxies 字段")
			}
			list = root.Content[i+1]
		}
	}
	if list == nil || list.Kind != yaml.SequenceNode || len(list.Content) == 0 || len(list.Content) > 256 {
		return nil, errors.New("订阅须包含 1 到 256 个内联 proxies 节点")
	}
	seen := make(map[string]bool)
	nodes := make([]map[string]any, 0, len(list.Content))
	for i, raw := range list.Content {
		bad := func() error { return fmt.Errorf("订阅节点 %d 的类型、名称或字段无效", i+1) }
		if raw.Kind != yaml.MappingNode || !safeYAML(raw, 0) {
			return nil, bad()
		}
		node := make(map[string]any)
		fields := make(map[string]bool)
		for j := 0; j < len(raw.Content); j += 2 {
			key := raw.Content[j].Value
			if fields[key] {
				return nil, bad()
			}
			fields[key] = true
			if slices.Contains(nodeFields, key) {
				var value any
				if raw.Content[j+1].Decode(&value) != nil {
					return nil, bad()
				}
				node[key] = value
			}
		}
		name, nameOK := node["name"].(string)
		server, serverOK := node["server"].(string)
		kind, kindOK := node["type"].(string)
		port, portOK := node["port"].(int)
		if !nameOK || len(name) == 0 || len(name) > 128 || strings.TrimSpace(name) != name ||
			strings.ContainsAny(name, ",\r\n\x00") || seen[name] || slices.ContainsFunc(reservedNodes, func(s string) bool { return strings.EqualFold(s, name) }) ||
			!serverOK || server == "" || len(server) > 253 || strings.ContainsAny(server, "/\\ \r\n@") ||
			!kindOK || !slices.Contains(supportedTypes, kind) || !portOK || port < 1 || port > 65535 {
			return nil, bad()
		}
		seen[name] = true
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func safeYAML(node *yaml.Node, depth int) bool {
	if depth > 8 || len(node.Content) > 128 {
		return false
	}
	switch node.Kind {
	case yaml.ScalarNode:
		return len(node.Value) <= 4096 && slices.Contains([]string{"!!str", "!!int", "!!float", "!!bool", "!!null"}, node.Tag)
	case yaml.MappingNode:
		keys := make(map[string]bool)
		for i := 0; i < len(node.Content); i += 2 {
			key := node.Content[i]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || keys[key.Value] || !safeYAML(key, depth+1) || !safeYAML(node.Content[i+1], depth+1) {
				return false
			}
			keys[key.Value] = true
		}
		return true
	case yaml.SequenceNode:
		for _, child := range node.Content {
			if !safeYAML(child, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
