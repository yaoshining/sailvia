package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// One transaction per table. -N fails on a collision; a :CHAIN declaration
// would silently flush an existing chain even with --noflush.
type legacyChain struct {
	tool, table, hook, name string
}

var (
	guard4         = legacyChain{"iptables", "filter", "INPUT", "SVL_INPUT"}
	guard6         = legacyChain{"ip6tables", "filter", "INPUT", "SVL_INPUT"}
	divert4        = legacyChain{"iptables", "mangle", "PREROUTING", "SVL_TPROXY"}
	dns4           = legacyChain{"iptables", "nat", "PREROUTING", "SVL_DNS"}
	output4        = legacyChain{"iptables", "mangle", "OUTPUT", "SVL_OUTPUT"}
	privateGuard   = legacyChain{"iptables", "filter", "FORWARD", "SVL_PRIVATE"}
	privateSNAT    = legacyChain{"iptables", "nat", "POSTROUTING", "SVL_PRIVATE_NAT"}
	privateIngress = legacyChain{"iptables", "raw", "PREROUTING", "SVL_PRIVATE_IN"}
	legacyChains   = []legacyChain{guard4, guard6, divert4, dns4}
	privateChains  = []legacyChain{privateGuard, privateSNAT, privateIngress} // Classify only after guard and NAT are in place.
)

const legacyMarker = runDir + "/fw3-owner"
const legacyTag = "-m comment --comment " + signature

func (c legacyChain) jump() string {
	return c.hook + " " + legacyTag + " -j " + c.name
}

func (c legacyChain) install(lan scope) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*%s\n-N %s\n", c.table, c.name)
	rule := func(body string) { fmt.Fprintf(&b, "-A %s %s %s\n", c.name, legacyTag, body) }
	switch c {
	case guard4, guard6:
		for _, proto := range []string{"tcp", "udp"} {
			if c == guard4 {
				rule("-p " + proto + " --dport 17892 -m conntrack --ctstate DNAT -m connmark --mark " + mark + "/" + mark + " -j RETURN")
			}
			rule("-p " + proto + " -m multiport --dports 17891,17892 -j DROP")
		}
	case output4:
		rule("-m mark --mark " + bypassMark + "/" + bypassMark + " -j RETURN")
		rule("-m conntrack --ctdir REPLY -j RETURN")
		rule("-m addrtype --dst-type LOCAL,BROADCAST,MULTICAST -j RETURN")
		for _, subnet := range lan.excludes() {
			rule("-d " + subnet + " -j RETURN")
		}
		for _, proto := range []string{"tcp", "udp"} {
			ports := "53,17891,17892"
			if proto == "tcp" && lan.ports.TCP != "" {
				rule("-p tcp -m multiport ! --dports " + lan.ports.TCP + " -j RETURN")
			}
			if proto == "udp" && lan.ports.UDPBypass != "" {
				rule("-p udp -m multiport --dports " + lan.ports.UDPBypass + " -j RETURN")
			}
			rule("-p " + proto + " -m multiport ! --dports " + ports + " -j MARK --set-xmark " + mark + "/" + mark)
		}
	case privateGuard, privateSNAT, privateIngress:
		if c == privateGuard {
			// The classification survives a destination change after raw.
			rule("! -o " + tailscaleDevice + " -m mark --mark " + privateMask + " -j DROP")
		}
		for _, src := range lan.private.Sources {
			for _, peer := range lan.private.Peers {
				match := "-s " + src + " -d " + peer
				ingress := "-i " + lan.iface + " " + match
				switch c {
				case privateGuard:
					rule(ingress + " ! -o " + tailscaleDevice + " -j DROP")
				case privateSNAT:
					rule(match + " -o " + tailscaleDevice + " -m mark --mark " + privateMask + " -m conntrack --ctdir ORIGINAL -j MASQUERADE")
				case privateIngress:
					// Commit both together before conntrack. Another ingress cannot
					// reuse a cached NAT binding even with the same original tuple.
					rule(ingress + " -j CT --zone-orig " + privateZone)
					rule(ingress + " -j MARK --set-xmark " + privateMask)
				}
			}
		}
	case divert4, dns4:
		if c == divert4 && lan.router {
			// Marked router-originated traffic is reinjected via lo. It
			// passed the complete scope checks in OUTPUT before rerouting.
			for _, proto := range []string{"tcp", "udp"} {
				rule("-i lo -m mark --mark " + mark + "/" + mark + " -p " + proto + " -j TPROXY --on-port 17891 --tproxy-mark " + mark + "/" + mark)
			}
		}
		rule("! -i " + lan.iface + " -j RETURN")
		rule("! -s " + lan.device + "/32 -j RETURN")
		if lan.private != nil {
			for _, peer := range lan.private.Peers {
				rule("-d " + peer + " -j RETURN")
			}
		}
		if c == dns4 {
			for _, proto := range []string{"tcp", "udp"} {
				dns := "-p " + proto + " --dport 53 -j "
				rule(dns + "CONNMARK --set-xmark " + mark + "/" + mark)
				rule(dns + "REDIRECT --to-ports 17892")
			}
			break
		}
		rule("-m addrtype --dst-type LOCAL,BROADCAST,MULTICAST -j RETURN")
		for _, subnet := range lan.excludes() {
			rule("-d " + subnet + " -j RETURN")
		}
		if lan.ports.TCP != "" {
			rule("-p tcp -m multiport ! --dports " + lan.ports.TCP + " -j RETURN")
		}
		if ports := lan.udpBypass(false); ports != "" {
			rule("-p udp -m multiport --dports " + ports + " -j RETURN")
		}
		for _, proto := range []string{"tcp", "udp"} {
			rule("-p " + proto + " -m multiport ! --dports 53,17891,17892 -j TPROXY --on-port 17891 --tproxy-mark " + mark + "/" + mark)
		}
	}
	fmt.Fprintf(&b, "-I %s\nCOMMIT\n", c.jump())
	return b.String()
}

func (c legacyChain) restore(input string, test bool) error {
	args := []string{"-w", "2", "--noflush"}
	if test {
		args = append(args, "--test")
	}
	if _, err := command(input, c.tool+"-restore", args...); err != nil {
		return fmt.Errorf("%s %s 规则操作失败，请检查 fw3 和内核模块", c.tool, c.table)
	}
	return nil
}

// Check both the exact hook and every member of our private chain. Do not
// flush a foreign chain, even if a different service reused the same name.
func (c legacyChain) inspect(dump string) (present, linked bool, err error) {
	inTable := false
	jump := legacyWords("-A " + c.jump())
	for _, line := range strings.Split(dump, "\n") {
		if strings.HasPrefix(line, "*") {
			inTable = line == "*"+c.table
		}
		if !inTable {
			continue
		}
		if strings.HasPrefix(line, ":"+c.name+" ") {
			present = true
		}
		if !strings.HasPrefix(line, "-A ") {
			continue
		}
		words := legacyWords(line)
		if len(words) < 3 {
			return false, false, errors.New("无法确认 fw3 规则格式")
		}
		switch {
		case slices.Equal(words, jump) && !linked:
			linked = true
		case words[1] == c.name && legacySigned(words[2:]):
			continue
		case words[1] == c.name || legacyReferences(words[2:], c.name):
			return false, false, errors.New("fw3 同名链包含非 Sailvia 规则，拒绝修改")
		}
	}
	if present != linked {
		return false, false, errors.New("fw3 链缺少所有权标记，请检查防火墙")
	}
	return present, linked, nil
}

func legacySigned(words []string) bool {
	for i := 0; i+1 < len(words); i++ {
		if words[i] == "--comment" || words[i] == "--log-prefix" {
			if words[i] == "--comment" && words[i+1] == signature {
				return true
			}
			i++
		}
	}
	return false
}

func legacyReferences(words []string, chain string) bool {
	for i := 0; i+1 < len(words); i++ {
		switch words[i] {
		case "--comment", "--log-prefix":
			i++
		case "-j", "--jump", "-g", "--goto":
			return words[i+1] == chain
		}
	}
	return false
}

func legacyDumps() (map[string]string, error) {
	dumps := map[string]string{}
	for _, tool := range []string{"iptables", "ip6tables"} {
		blob, err := command("", tool+"-save")
		if err != nil || !strings.Contains(string(blob), "*filter\n") {
			return nil, errors.New("无法读取 fw3 IPv4 / IPv6 防火墙")
		}
		dumps[tool] = string(blob)
	}
	return dumps, nil
}

func legacyOwned() (bool, error) {
	data, err := os.ReadFile(legacyMarker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || string(data) != signature {
		return false, errors.New("无法确认 fw3 接管所有权")
	}
	return true, nil
}

func checkLegacy(lan *scope) (bool, error) {
	owned, err := legacyOwned()
	if err != nil {
		return false, err
	}
	if _, err := exec.LookPath("fw3"); err != nil {
		return false, errors.New("此构建仅支持 firewall3")
	}
	if _, err := exec.LookPath("nft"); err == nil {
		tables, err := command("", "nft", "list", "tables")
		if err != nil || len(strings.TrimSpace(string(tables))) != 0 {
			return false, errors.New("检测到 nftables，无法确认 fw3 独占接管")
		}
	}
	dumps, err := legacyDumps()
	if err != nil {
		return false, err
	}
	if !strings.Contains(dumps["iptables"], "!fw3") {
		return false, errors.New("未检测到运行中的 firewall3")
	}
	for _, c := range append(append(slices.Clone(legacyChains), output4), privateChains...) {
		present, _, err := c.inspect(dumps[c.tool])
		if err != nil {
			return false, err
		}
		if present && !owned {
			return false, errors.New("fw3 接管链已被占用")
		}
	}
	if lan != nil {
		if lan.private != nil {
			if err := legacyPrivateResources(dumps["iptables"], owned); err != nil {
				return false, err
			}
		}
		if err := legacyScopeConflict(dumps["iptables"], *lan, owned); err != nil {
			return false, err
		}
	}
	for _, tool := range []string{"iptables", "ip6tables"} {
		v, err := command("", tool, "-V")
		if err != nil || !strings.Contains(string(v), "(legacy)") {
			return false, errors.New("fw3 需要 iptables-legacy 和 ip6tables-legacy")
		}
	}
	if _, err := command("", "conntrack", "-L", "-f", "ipv4", "--mark", mark+"/"+mark, "-p", "udp", "--dport", "53", "--reply-port-src", "17892"); err != nil {
		return false, errors.New("fw3 需要 conntrack 工具和内核连接跟踪支持")
	}
	return owned, nil
}

func prepareLegacy(lan scope) error {
	chains := legacyChains
	if lan.router {
		chains = append(slices.Clone(chains), output4)
	}
	if lan.private != nil {
		chains = append(slices.Clone(chains), privateChains...)
	}
	for _, c := range chains {
		if err := c.restore(c.install(lan), true); err != nil {
			return err
		}
	}
	if err := os.WriteFile(legacyMarker, []byte(signature), 0600); err != nil {
		return errors.New("无法保存 fw3 清理标记")
	}
	for _, c := range []legacyChain{guard4, guard6} {
		if err := c.restore(c.install(lan), false); err != nil {
			return err
		}
	}
	return nil
}

func enableLegacy(lan scope) error {
	chains := []legacyChain{divert4, dns4}
	if lan.router {
		chains = append(chains, output4)
	}
	if lan.private != nil {
		chains = append(chains, privateChains...)
	}
	for _, c := range chains {
		if err := c.restore(c.install(lan), false); err != nil {
			return err
		}
	}
	return nil
}

// Only plain absence is repairable. A moved hook, empty chain, duplicate
// link or foreign reference is not equivalent to a normal fw3 flush.
func (c legacyChain) fingerprint(dump string) ([32]byte, bool, error) {
	present, _, err := c.inspect(dump)
	if err != nil || !present {
		return [32]byte{}, present, err
	}
	var lines strings.Builder
	inTable, first := false, true
	for _, line := range strings.Split(dump, "\n") {
		if strings.HasPrefix(line, "*") {
			inTable = line == "*"+c.table
		}
		if !inTable {
			continue
		}
		if first && strings.HasPrefix(line, "-A "+c.hook+" ") {
			if !slices.Equal(legacyWords(line), legacyWords("-A "+c.jump())) {
				return [32]byte{}, true, errors.New("fw3 Sailvia 挂接不再位于链首")
			}
			first = false
		}
		if strings.HasPrefix(line, "-A "+c.name+" ") {
			lines.WriteString(line + "\n")
		}
	}
	if first || lines.Len() == 0 {
		return [32]byte{}, true, errors.New("fw3 Sailvia 规则链已空或挂接丢失")
	}
	return sha256.Sum256([]byte(lines.String())), true, nil
}

func legacyFingerprint(dumps map[string]string, router bool) ([32]byte, error) {
	var combined []byte
	chains := legacyChains
	if router {
		chains = append(slices.Clone(chains), output4)
	}
	for _, c := range chains {
		hash, present, err := c.fingerprint(dumps[c.tool])
		if err != nil || !present {
			return [32]byte{}, errors.New("fw3 接管或端口保护规则已丢失")
		}
		combined = append(combined, hash[:]...)
	}
	return sha256.Sum256(combined), nil
}

func cleanupLegacy() error { return cleanupLegacyCapture(false) }

func cleanupLegacyCapture(keepPrivate bool) error {
	owned, err := legacyOwned()
	if !owned || err != nil {
		return err
	}
	dumps, err := legacyDumps()
	if err != nil {
		return err
	}
	chains := []legacyChain{output4, dns4, divert4, guard6, guard4}
	if !keepPrivate {
		chains = append([]legacyChain{privateIngress, privateSNAT, privateGuard}, chains...)
	}
	var failed error
	for _, c := range chains {
		present, _, err := c.inspect(dumps[c.tool])
		if err == nil && present {
			err = c.restore(fmt.Sprintf("*%s\n-D %s\n-F %s\n-X %s\nCOMMIT\n", c.table, c.jump(), c.name, c.name), false)
		}
		failed = errors.Join(failed, err)
	}
	if err := errors.Join(failed, cleanupRoutes(), cleanupDNS("tcp"), cleanupDNS("udp")); err != nil {
		return err
	}
	if keepPrivate {
		return nil
	}
	return os.Remove(legacyMarker)
}
