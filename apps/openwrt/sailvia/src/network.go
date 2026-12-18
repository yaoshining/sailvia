package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	ownTable   = "sailvia_mvp"
	signature  = "sailvia-owned-v1"
	mark       = "0x40000000"
	routeTable = "17891"
)

type scope struct {
	device   string
	iface    string
	subnet   string
	gateways []string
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
	if !validDevice(device) {
		return scope{}, errors.New("请填写一台测试设备的 IPv4 地址")
	}
	blob, err := command("", "ubus", "call", "network.interface.lan", "status")
	var lan struct {
		Up        bool
		Interface string `json:"l3_device"`
		IPv4      []struct {
			Address string
			Mask    int
		} `json:"ipv4-address"`
	}
	if err != nil || json.Unmarshal(blob, &lan) != nil || !lan.Up || !interfaceName.MatchString(lan.Interface) {
		return scope{}, errors.New("无法确认已启用的 LAN 接口")
	}
	ip := netip.MustParseAddr(device)
	selected := scope{device: device, iface: lan.Interface}
	for _, addr := range lan.IPv4 {
		router, err := netip.ParseAddr(addr.Address)
		if err != nil || !router.Is4() || addr.Mask < 1 || addr.Mask > 30 {
			continue
		}
		selected.gateways = append(selected.gateways, router.String())
		subnet := netip.PrefixFrom(router, addr.Mask).Masked()
		last := subnet.Addr().As4()
		for bit := addr.Mask; bit < 32; bit++ {
			last[bit/8] |= 1 << (7 - bit%8)
		}
		if ip == router || ip == subnet.Addr() || ip == netip.AddrFrom4(last) {
			return scope{}, errors.New("测试设备地址不能是路由器、网络或广播地址")
		}
		if subnet.Contains(ip) {
			selected.subnet = subnet.String()
		}
	}
	if selected.subnet == "" {
		return scope{}, errors.New("测试设备须位于当前 LAN 的直连网段")
	}
	return selected, nil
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

func checkConflicts(ownCorePID int) error {
	rows, err := nftRules()
	if err != nil {
		return err
	}
	found, owned := ownNFT(rows)
	if found && !owned {
		return errors.New("Sailvia 防火墙表名称已被占用")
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
				return errors.New("检测到防火墙流量卸载，请先停用流量卸载")
			}
			if owned && loc.Family == "inet" && (loc.Table == ownTable || (kind == "table" && loc.Name == ownTable)) {
				continue
			}
			if knownProxy.Match(raw) || bytes.Contains(raw, []byte("1073741824")) || (kind == "rule" && transparent.Match(raw)) {
				return errors.New("检测到其他透明代理或 DNS 重定向规则")
			}
		}
	}
	if !fw4 {
		return errors.New("未检测到 OpenWrt firewall4，接管需要 fw4")
	}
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
	for _, tool := range []string{"iptables-save", "ip6tables-save"} {
		if _, err := exec.LookPath(tool); err == nil {
			dump, err := command("", tool)
			if err != nil || legacyProxy.Match(dump) {
				return errors.New("检测到旧版防火墙冲突或无法检查其规则")
			}
		}
	}
	rules, err := command("", "ip", "-4", "rule", "show")
	if err != nil {
		return errors.New("无法检查 IPv4 策略路由")
	}
	for _, line := range strings.Split(strings.TrimSpace(string(rules)), "\n") {
		parts := strings.Fields(line)
		switch {
		case len(parts) == 5 && parts[1] == "from" && parts[2] == "all" && parts[3] == "lookup" &&
			slices.Contains([]string{"0:", "32766:", "32767:"}, parts[0]) && slices.Contains([]string{"local", "main", "default"}, parts[4]):
		case owned && len(parts) == 7 && parts[0] == routeTable+":" && parts[3] == "fwmark" && parts[4] == mark+"/"+mark && parts[5] == "lookup" && parts[6] == routeTable:
		default:
			return errors.New("检测到其他 IPv4 策略路由，请先检查路由冲突")
		}
	}
	return nil
}

func guardRules() string {
	return fmt.Sprintf("add table inet %s { comment \"%s\"; }\n"+
		"add chain inet %s ports { type filter hook input priority -10; policy accept; }\n"+
		"add rule inet %s ports ct status dnat ct mark & %s == %s meta l4proto { tcp, udp } th dport 17892 return\n"+
		"add rule inet %s ports meta l4proto { tcp, udp } th dport { 17891, 17892 } drop\n",
		ownTable, signature, ownTable, ownTable, mark, mark, ownTable)
}

func captureRules(s scope) string {
	return fmt.Sprintf(`add chain inet %[1]s divert { type filter hook prerouting priority -151; policy accept; }
add chain inet %[1]s dns { type nat hook prerouting priority -101; policy accept; }
add rule inet %[1]s divert meta nfproto != ipv4 return
add rule inet %[1]s divert iifname != "%[2]s" return
add rule inet %[1]s divert ip saddr != %[3]s return
add rule inet %[1]s divert meta l4proto != { tcp, udp } return
add rule inet %[1]s divert th dport 53 return
add rule inet %[1]s divert fib daddr type { local, broadcast, multicast } return
add rule inet %[1]s divert ip daddr { %[5]s, 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 224.0.0.0/4, 240.0.0.0/4 } return
add rule inet %[1]s divert th dport { 17891, 17892 } return
add rule inet %[1]s divert tproxy ip to :17891 meta mark set meta mark | %[4]s accept
add rule inet %[1]s dns iifname "%[2]s" ip saddr %[3]s meta l4proto { tcp, udp } th dport 53 ct mark set ct mark | %[4]s redirect to :17892
`, ownTable, s.iface, s.device, mark, s.subnet)
}

func nftApply(rules string, check bool) error {
	args := []string{"-f", "-"}
	if check {
		args = append([]string{"-c"}, args...)
	}
	_, err := command(rules, "nft", args...)
	return err
}

func setupRoutes() error {
	// Refuse any pre-existing route in our allocated table. iproute2 uses
	// "FIB table does not exist" (exit 2) for tables without any routes.
	output, err := command("", "ip", "-4", "route", "show", "table", routeTable)
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !bytes.Contains(exit.Stderr, []byte("FIB table does not exist")) {
			return errors.New("无法检查接管路由表")
		}
	}
	if len(bytes.TrimSpace(output)) != 0 {
		return errors.New("接管路由表已被其他服务使用")
	}
	if _, err = command("", "ip", "-4", "route", "add", "local", "0.0.0.0/0", "dev", "lo", "proto", "186", "table", routeTable); err != nil {
		return errors.New("无法添加 Sailvia 本地路由")
	}
	if _, err = command("", "ip", "-4", "rule", "add", "pref", routeTable, "fwmark", mark+"/"+mark, "lookup", routeTable); err != nil {
		return errors.New("无法添加 Sailvia 策略路由")
	}
	return nil
}

func cleanupNetwork() error {
	rows, err := nftRules()
	if err != nil {
		return err
	}
	found, owned := ownNFT(rows)
	if !found || !owned {
		return nil
	}
	// Removing capture also removes the private-port guard. Call only after
	// Mihomo has stopped, or when there is no managed core.
	if err := nftApply("delete table inet "+ownTable+"\n", false); err != nil {
		return errors.New("无法删除 Sailvia 防火墙表")
	}
	_, _ = command("", "conntrack", "-D", "-f", "ipv4", "--mark", mark+"/"+mark)
	// The exact protocol and match tuple avoid deleting unrelated routes.
	_, _ = command("", "ip", "-4", "rule", "del", "pref", routeTable, "fwmark", mark+"/"+mark, "lookup", routeTable)
	_, _ = command("", "ip", "-4", "route", "del", "local", "0.0.0.0/0", "dev", "lo", "proto", "186", "table", routeTable)
	return nil
}
