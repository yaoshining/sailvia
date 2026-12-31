package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	ownTable    = "sailvia_mvp"
	signature   = "sailvia-owned-v1"
	mark        = "0x40000000"
	bypassMark  = "0x20000000"
	bypassValue = 0x20000000
	routeTable  = "17891"
)

// Set by the E20C trial build only. Never guess the backend on a live router.
var firewallBackend = "fw4"

type scope struct {
	ports      PortScope
	openAIQUIC bool
	router     bool
	device     string
	iface      string
	subnets    []string
	private    *privatePlan
}

var interfaceName = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,15}$")

func command(input string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Output()
}

func lanScope(device string) (scope, error) {
	blob, err := command("", "ubus", "call", "network.interface.lan", "status")
	if err != nil {
		return scope{}, errors.New("无法读取 LAN 接口")
	}
	return parseLAN(device, blob)
}

func parseLAN(device string, blob []byte) (scope, error) {
	var lan struct {
		Up        bool
		Interface string `json:"l3_device"`
		IPv4      []struct {
			Address string
			Mask    int
		} `json:"ipv4-address"`
	}
	if json.Unmarshal(blob, &lan) != nil || !lan.Up || !interfaceName.MatchString(lan.Interface) {
		return scope{}, errors.New("无法确认已启用的 LAN 接口")
	}
	if !validDevice(device) {
		return scope{}, errors.New("请填写一台测试设备的 IPv4 地址")
	}
	ip := netip.MustParseAddr(device)
	inLAN := false
	selected := scope{device: device, iface: lan.Interface}
	for _, addr := range lan.IPv4 {
		router, err := netip.ParseAddr(addr.Address)
		if err != nil || !router.Is4() || addr.Mask < 1 || addr.Mask > 32 {
			return scope{}, errors.New("无法确认 LAN 直连网段")
		}
		subnet := netip.PrefixFrom(router, addr.Mask).Masked()
		selected.subnets = append(selected.subnets, subnet.String())
		last := subnet.Addr().As4()
		for bit := addr.Mask; bit < 32; bit++ {
			last[bit/8] |= 1 << (7 - bit%8)
		}
		if ip == router || ip == subnet.Addr() || ip == netip.AddrFrom4(last) {
			return scope{}, errors.New("测试设备地址不能是路由器、网络或广播地址")
		}
		if subnet.Contains(ip) {
			inLAN = true
		}
	}
	if !inLAN {
		return scope{}, errors.New("测试设备须位于当前 LAN 的直连网段")
	}
	return selected, nil
}

// With br_netfilter, bridged packets can hit prerouting before the IP
// stack, breaking TPROXY socket delivery or capturing LAN-to-LAN traffic.
// Both switches are effective independently. Never change either on a router.
func checkBridgeFilters(root fs.FS, iface string) error {
	bridge := "sys/class/net/" + iface + "/bridge"
	if _, err := fs.Stat(root, bridge); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return errors.New("无法确认 LAN 网桥状态")
	}
	for _, path := range []string{"proc/sys/net/bridge/bridge-nf-call-iptables", bridge + "/nf_call_iptables"} {
		value, err := fs.ReadFile(root, path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // br_netfilter is optional.
		}
		if err != nil {
			return errors.New("无法检查 LAN 网桥 IPv4 过滤状态")
		}
		if strings.TrimSpace(string(value)) != "0" {
			return errors.New("LAN 网桥启用了 IPv4 网桥过滤（br_netfilter），无法安全接管")
		}
	}
	return nil
}

type nftRow map[string]json.RawMessage

func nftRules() ([]nftRow, error) {
	blob, err := command("", "nft", "-j", "list", "ruleset")
	var rules struct {
		Entries []nftRow `json:"nftables"`
	}
	if err != nil || json.Unmarshal(blob, &rules) != nil || len(rules.Entries) == 0 {
		return nil, errors.New("无法检查 nftables 防火墙")
	}
	return rules.Entries, nil
}

func ownNFT(rows []nftRow) (found, owned bool) {
	for _, row := range rows {
		var entry struct{ Family, Name, Comment string }
		if json.Unmarshal(row["table"], &entry) == nil && entry.Family == "inet" && entry.Name == ownTable {
			return true, entry.Comment == signature
		}
	}
	return false, false
}

var knownProxy = regexp.MustCompile("(?i)(passwall|openclash|mihomo|clash|mosdns|smartdns|sing-box|shadowsocks|(^|[^a-z])ssr([^a-z]|$)|xray|v2ray|homeproxy|nikki|dae\\.service)")
var transparent = regexp.MustCompile("(?i)\"(tproxy|redirect)\"|\"transparent\"")
var legacyProxy = regexp.MustCompile("(?i)-j (tproxy|redirect)|passwall|openclash")

func checkNFT() (bool, error) {
	rows, err := nftRules()
	if err != nil {
		return false, err
	}
	found, owned := ownNFT(rows)
	if found && !owned {
		return false, errors.New("Sailvia 防火墙表名称已被占用")
	}
	fw4 := false
	for _, row := range rows {
		for kind, raw := range row {
			var loc struct{ Family, Table, Name string }
			if json.Unmarshal(raw, &loc) != nil {
				continue
			}
			if kind == "table" && loc.Family == "inet" && loc.Name == "fw4" {
				fw4 = true
			}
			if kind == "flowtable" && loc.Family == "inet" && loc.Table == "fw4" {
				return false, errors.New("检测到防火墙流量卸载，请先停用流量卸载")
			}
			if owned && loc.Family == "inet" && (loc.Table == ownTable || (kind == "table" && loc.Name == ownTable)) {
				continue
			}
			if knownProxy.Match(raw) || (bytes.Contains(raw, []byte("1073741824")) || bytes.Contains(raw, []byte("536870912"))) || (kind == "rule" && transparent.Match(raw)) {
				return false, errors.New("检测到其他透明代理或 DNS 重定向规则")
			}
		}
	}
	if !fw4 {
		return false, errors.New("未检测到 OpenWrt firewall4，接管需要 fw4")
	}
	for _, tool := range []string{"iptables-save", "ip6tables-save"} {
		if _, err := exec.LookPath(tool); err == nil {
			dump, err := command("", tool)
			if err != nil || legacyProxy.Match(dump) {
				return false, errors.New("检测到旧版防火墙冲突或无法检查其规则")
			}
		}
	}
	return owned, nil
}

func checkConflicts(ownCorePID int, lan *scope) error {
	check := checkNFT
	if firewallBackend == "fw3" {
		check = func() (bool, error) { return checkLegacy(lan) }
	}
	owned, err := check()
	if err != nil {
		return err
	}
	if firewallBackend != "fw3" {
		entries, err := filepath.Glob("/proc/[0-9]*/comm")
		if err != nil || len(entries) == 0 {
			return errors.New("无法检查运行中的代理进程")
		}
		for _, path := range entries {
			if path == fmt.Sprintf("/proc/%d/comm", ownCorePID) {
				continue
			}
			name, err := os.ReadFile(path)
			if err == nil && knownProxy.Match(bytes.TrimSpace(name)) {
				return errors.New("检测到运行中的其他代理核心或 DNS 服务")
			}
		}
	}
	rules, err := command("", "ip", "-4", "rule", "show")
	if err != nil {
		return errors.New("无法检查 IPv4 策略路由")
	}
	if !owned {
		if err := checkRouteTableFree(); err != nil {
			return err
		}
	}
	policy := string(rules)
	if firewallBackend == "fw3" {
		paths, err := readPrivateRules(privateMarker)
		if err != nil {
			return err
		}
		if paths != nil || lan != nil && lan.private != nil {
			policy, _, err = privatePolicyRules(policy, paths)
			if err != nil {
				return err
			}
		}
	}
	return checkPolicyRules(policy, owned, firewallBackend == "fw3", lan)
}

func guardRules() string {
	return fmt.Sprintf("create table inet %s { comment \"%s\"; }\n"+
		"add chain inet %s ports { type filter hook input priority -10; policy accept; }\n"+
		"add rule inet %s ports ct status dnat ct mark & %s == %s meta l4proto { tcp, udp } th dport 17892 return\n"+
		"add rule inet %s ports meta l4proto { tcp, udp } th dport { 17891, 17892 } drop\n",
		ownTable, signature, ownTable, ownTable, mark, mark, ownTable)
}

// Prefer a dedicated fw3 priority after the kernel's local rule, and before
// normal multi-WAN routing. Only packets carrying our reserved bit match it.
func capturePriority() string {
	if firewallBackend == "fw3" {
		return "100"
	}
	return routeTable
}

func checkPolicyRules(rules string, owned, legacy bool, lan *scope) error {
	pref := routeTable
	if legacy {
		pref = "100"
	}
	capturePref, _ := strconv.Atoi(pref)
	ownRules := 0
	stock := map[string]string{"0:": "local", "32766:": "main", "32767:": "default"}
	for _, line := range strings.Split(strings.TrimSpace(rules), "\n") {
		parts := strings.Fields(line)
		if len(parts) == 5 && parts[1] == "from" && parts[2] == "all" && parts[3] == "lookup" && stock[parts[0]] == parts[4] {
			continue
		}
		if owned && len(parts) == 7 && parts[0] == pref+":" && parts[1] == "from" && parts[2] == "all" && parts[3] == "fwmark" && parts[4] == mark+"/"+mark && parts[5] == "lookup" && parts[6] == routeTable {
			ownRules++
			if ownRules == 1 {
				continue
			}
		}
		if !legacy || len(parts) == 0 {
			return errors.New("检测到其他 IPv4 策略路由，请先检查路由冲突")
		}
		prio, err := strconv.Atoi(strings.TrimSuffix(parts[0], ":"))
		if err != nil || prio < 0 {
			return errors.New("无法确认 IPv4 策略路由优先级")
		}
		if prio == capturePref {
			return fmt.Errorf("IPv4 策略路由优先级 %d 已被占用", prio)
		}
		var ingress string
		// Do not ignore selectors under a negated rule. Unknown early rules
		// are rejected below, regardless of their routing action.
		negated := slices.Contains(parts[1:], "not")
		for i := 1; i+1 < len(parts); i++ {
			switch parts[i] {
			case "lookup", "table":
				if parts[i+1] == routeTable {
					return fmt.Errorf("IPv4 策略路由优先级 %d 引用了 Sailvia 路由表", prio)
				}
			case "iif":
				ingress = parts[i+1]
			case "fwmark":
				value, maskText, masked := strings.Cut(parts[i+1], "/")
				val, err := strconv.ParseUint(value, 0, 32)
				mask := uint64(0xffffffff)
				if masked && err == nil {
					mask, err = strconv.ParseUint(maskText, 0, 32)
				}
				if err != nil {
					return fmt.Errorf("无法确认 IPv4 策略路由优先级 %d 的标记", prio)
				}
				if val&mask&0x60000000 != 0 || lan != nil && lan.private != nil && mask&privateMarkBits != 0 {
					return fmt.Errorf("IPv4 策略路由优先级 %d 使用了 Sailvia 保留标记", prio)
				}
			}
		}
		if prio < capturePref && lan != nil && (negated || ingress == "" || ingress == lan.iface || (lan.router && ingress == "lo")) {
			return fmt.Errorf("IPv4 策略路由优先级 %d 可能先于 Sailvia 处理所选流量", prio)
		}
	}
	return nil
}

const excludedIPv4 = "0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 224.0.0.0/4 240.0.0.0/4"

func (s scope) excludes() []string {
	return append(slices.Clone(s.subnets), strings.Fields(excludedIPv4)...)
}

func captureRules(s scope) string {
	limits := func(chain string, router bool) string {
		var rules string
		prefix := "add rule inet " + ownTable + " " + chain
		if s.ports.TCP != "" {
			rules += prefix + " tcp dport != { " + s.ports.TCP + " } return\n"
		}
		if ports := s.udpBypass(router); ports != "" {
			rules += prefix + " udp dport { " + ports + " } return\n"
		}
		return rules
	}
	var localDelivery string
	if s.router {
		localDelivery = fmt.Sprintf("add rule inet %s divert iifname \"lo\" meta mark & %s == %s meta l4proto { tcp, udp } tproxy ip to :17891 accept\n", ownTable, mark, mark)
	}
	rules := fmt.Sprintf(`add chain inet %[1]s divert { type filter hook prerouting priority -151; policy accept; }
add chain inet %[1]s dns { type nat hook prerouting priority -101; policy accept; }
add rule inet %[1]s divert meta nfproto != ipv4 return
%[7]sadd rule inet %[1]s divert iifname != "%[2]s" return
add rule inet %[1]s divert ip saddr != %[3]s return
add rule inet %[1]s divert meta l4proto != { tcp, udp } return
add rule inet %[1]s divert th dport 53 return
add rule inet %[1]s divert fib daddr type { local, broadcast, multicast } return
add rule inet %[1]s divert ip daddr { %[5]s } return
add rule inet %[1]s divert th dport { 17891, 17892 } return
%[6]sadd rule inet %[1]s divert meta l4proto { tcp, udp } tproxy ip to :17891 meta mark set meta mark | %[4]s accept
add rule inet %[1]s dns iifname "%[2]s" ip saddr %[3]s meta l4proto { tcp, udp } th dport 53 ct mark set ct mark | %[4]s redirect to :17892
`, ownTable, s.iface, s.device, mark, strings.Join(s.excludes(), ", "), limits("divert", false), localDelivery)
	if !s.router {
		return rules
	}
	return rules + fmt.Sprintf(`add chain inet %[1]s output { type route hook output priority -151; policy accept; }
add rule inet %[1]s output meta nfproto != ipv4 return
add rule inet %[1]s output meta mark & %[2]s != 0 return
add rule inet %[1]s output ct direction reply return
add rule inet %[1]s output meta l4proto != { tcp, udp } return
add rule inet %[1]s output fib daddr type { local, broadcast, multicast } return
add rule inet %[1]s output ip daddr { %[3]s } return
add rule inet %[1]s output th dport { 53, 17891, 17892 } return
%[4]sadd rule inet %[1]s output meta mark set meta mark | %[5]s
`, ownTable, bypassMark, strings.Join(s.excludes(), ", "), limits("output", true), mark)
}

func nftFingerprint() ([32]byte, error) {
	output, err := command("", "nft", "-s", "list", "table", "inet", ownTable)
	if err != nil || !bytes.Contains(output, []byte("hook output")) || !bytes.Contains(output, []byte("tproxy ip")) {
		return [32]byte{}, errors.New("路由器本机接管规则已丢失")
	}
	return sha256.Sum256(output), nil
}

func nftApply(rules string, check bool) error {
	args := []string{"-f", "-"}
	if check {
		args = append([]string{"-c"}, args...)
	}
	_, err := command(rules, "nft", args...)
	return err
}

// Check the table before acquiring the nft ownership marker. Otherwise
// cleanup after a collision could delete a pre-existing local route.
func checkRouteTableFree() error {
	// Older iproute2/kernel pairs reject a targeted dump of a table that
	// has never existed. A successful dump of all tables distinguishes an
	// unused ID from a command failure without matching localized stderr.
	output, err := command("", "ip", "-4", "-N", "-j", "route", "show", "table", "all")
	if err != nil {
		return errors.New("无法检查接管路由表：IPv4 路由读取失败")
	}
	return checkRouteDump(output)
}

func checkRouteDump(output []byte) error {
	var rows []struct {
		Destination string          `json:"dst"`
		Table       json.RawMessage `json:"table"`
	}
	invalid := errors.New("无法检查接管路由表：IPv4 路由数据格式不明")
	if json.Unmarshal(output, &rows) != nil || rows == nil {
		return invalid
	}
	wanted, _ := strconv.ParseUint(routeTable, 10, 32)
	for _, row := range rows {
		if row.Destination == "" {
			return invalid
		}
		if len(row.Table) == 0 { // iproute2 omits the implicit main table.
			continue
		}
		table := string(row.Table)
		if row.Table[0] == '"' && json.Unmarshal(row.Table, &table) != nil {
			return invalid
		}
		id, err := strconv.ParseUint(table, 10, 32)
		if err != nil || id == 0 {
			return invalid
		}
		if id == wanted {
			return errors.New("接管路由表已被其他服务使用")
		}
	}
	return nil
}

func setupRoutes() error {
	if _, err := command("", "ip", "-4", "route", "add", "local", "0.0.0.0/0", "dev", "lo", "proto", "186", "table", routeTable); err != nil {
		return errors.New("无法添加 Sailvia 本地路由")
	}
	if _, err := command("", "ip", "-4", "rule", "add", "pref", capturePriority(), "fwmark", mark+"/"+mark, "lookup", routeTable); err != nil {
		return errors.New("无法添加 Sailvia 策略路由")
	}
	return nil
}

// conntrack -D exits nonzero even for zero matches. Confirm absence on
// failure, including when retrying a partially completed cleanup.
func cleanupDNS(proto string) error {
	filter := []string{"-f", "ipv4", "--mark", mark + "/" + mark, "-p", proto, "--dport", "53", "--reply-port-src", "17892"}
	if _, err := command("", "conntrack", append([]string{"-D"}, filter...)...); err != nil {
		left, err := command("", "conntrack", append([]string{"-L"}, filter...)...)
		if err != nil || len(bytes.TrimSpace(left)) != 0 {
			return errors.New("无法清理 Sailvia 的 DNS 连接跟踪")
		}
	}
	return nil
}

func cleanupRoutes() error {
	priorities := []string{capturePriority()}
	if firewallBackend == "fw3" {
		// Only called after verifying ownership; recover a previous fw3
		// build's exact tuple if an upgrade was interrupted.
		priorities = append(priorities, routeTable)
	}
	for _, priority := range priorities {
		if _, err := command("", "ip", "-4", "rule", "del", "pref", priority, "fwmark", mark+"/"+mark, "lookup", routeTable); err != nil {
			left, err := command("", "ip", "-4", "rule", "show", "pref", priority, "fwmark", mark+"/"+mark, "lookup", routeTable)
			if err != nil || len(bytes.TrimSpace(left)) != 0 {
				return errors.New("无法移除 Sailvia 策略路由")
			}
		}
	}
	if _, err := command("", "ip", "-4", "route", "del", "local", "0.0.0.0/0", "dev", "lo", "proto", "186", "table", routeTable); err != nil {
		if checkRouteTableFree() != nil {
			return errors.New("无法移除 Sailvia 本地路由")
		}
	}
	return nil
}

func prepareNetwork(lan scope) error {
	if err := checkRouteTableFree(); err != nil {
		return err
	}
	if firewallBackend == "fw3" {
		return prepareLegacy(lan)
	}
	if err := nftApply(guardRules()+captureRules(lan), true); err != nil {
		return errors.New("nftables 接管规则预检失败，请检查内核 TPROXY 支持")
	}
	if err := nftApply(guardRules(), false); err != nil {
		return errors.New("无法保护 Sailvia 的内部监听端口")
	}
	return nil
}

func enableNetwork(lan scope) error {
	if firewallBackend == "fw3" {
		return enableLegacy(lan)
	}
	if err := nftApply(captureRules(lan), false); err != nil {
		return errors.New("无法启用 Sailvia 接管规则")
	}
	return nil
}

func cleanupNetwork() error {
	if firewallBackend == "fw3" {
		return cleanupLegacy()
	}
	rows, err := nftRules()
	if err != nil {
		return err
	}
	found, owned := ownNFT(rows)
	if !found || !owned {
		return nil
	}
	// Only called after the core stops. Stop new captures first but keep
	// the ownership marker so partial failures can be retried.
	if err := nftApply("flush table inet "+ownTable+"\n", false); err != nil {
		return errors.New("无法撤销 Sailvia 接管规则")
	}
	if err := errors.Join(cleanupRoutes(), cleanupDNS("tcp"), cleanupDNS("udp")); err != nil {
		return err
	}
	if err := nftApply("delete table inet "+ownTable+"\n", false); err != nil {
		return errors.New("无法删除 Sailvia 防火墙表")
	}
	return nil
}
