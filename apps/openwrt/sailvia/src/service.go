package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type failure struct {
	Stage   string    `json:"stage"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

type engine struct {
	legacyRules [32]byte
	cmd         *exec.Cmd
	done        chan struct{}
	started     time.Time
	version     string
}

type subscriptionPreview struct {
	feed         Feed
	subscription Subscription
	token        string
	revision     uint64
	expires      time.Time
}

type privatePreview struct {
	snapshot *Snapshot
	token    string
}

type service struct {
	stopping       bool
	readOnly       bool
	restoring      bool
	fetching       bool
	pending        *subscriptionPreview
	privatePreview *privatePreview
	privateRuntime *privateRuntime
	mu             sync.Mutex
	state          State
	statePath      string
	coreSocket     string
	dir            string
	binary         string
	active         *engine
	lastError      *failure
	transition     func(*Snapshot) error
}

func unixClient(path string) *http.Client {
	return &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", path)
			},
		},
	}
}

func coreRequest(socket, method, path, body string, result any) error {
	req, err := http.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := unixClient(socket).Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return errors.New("Mihomo API 不可用")
	}
	if result != nil {
		return json.NewDecoder(io.LimitReader(response.Body, maxInput)).Decode(result)
	}
	return nil
}

var coreRuleIndex = regexp.MustCompile("rules\\[([0-9]+)\\]")

func (s *service) validate(snapshot *Snapshot) (map[string]any, error) {
	dataDir := s.dataDir(snapshot)
	if snapshot.Settings.SystemGeo {
		rules := snapshot.Settings.Rules
		if d := snapshot.Settings.DNS; d != nil {
			for _, selector := range d.DirectFor {
				if dnsGeoMatch(selector) {
					rules = append(append([]Rule(nil), rules...), Rule{Kind: "GEOSITE", Enabled: true})
					break
				}
			}
			for _, selector := range d.Routes {
				if dnsGeoMatch(selector.Match) {
					rules = append(append([]Rule(nil), rules...), Rule{Kind: "GEOSITE", Enabled: true})
					break
				}
			}
		}
		if err := copyGeoFiles("/usr/share/v2ray", dataDir, rules); err != nil {
			return nil, err
		}
	}
	cfg, err := compileConfig(snapshot, dataDir, s.coreSocket)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(s.dir, "check.json")
	if err := writeJSON(path, cfg); err != nil {
		return nil, errors.New("无法写入待验证配置")
	}
	defer os.Remove(path)
	args := []string{"-t", "-d", dataDir, "-f", path}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.binary, args...)
	// Private output is used only to identify a candidate rule position.
	output, err := cmd.CombinedOutput()
	if err == nil {
		return cfg, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("Mihomo 配置校验超时")
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("未找到 Mihomo 核心")
	}
	if match := coreRuleIndex.FindSubmatch(output); len(match) > 1 {
		idx, _ := strconv.Atoi(string(match[1]))
		if snapshot.Settings.OpenAIQUIC {
			prefix := 1 // scoped DIRECT fallback
			for _, r := range snapshot.Settings.Rules {
				if r.Enabled && openAIQUICMatch(r, strings.ToLower(strings.TrimSpace(r.Value))) {
					prefix++
				}
			}
			if idx < prefix {
				return nil, errors.New("Mihomo 拒绝 OpenAI QUIC 分流，请检查核心或 OpenAI Geo 集合")
			}
			idx -= prefix
		}
		enabled := 0
		for i, r := range snapshot.Settings.Rules {
			if !r.Enabled {
				continue
			}
			if enabled == idx {
				return nil, fmt.Errorf("Mihomo 拒绝第 %d 条规则，请检查匹配值或 Geo 集合", i+1)
			}
			enabled++
		}
	}
	for i, r := range snapshot.Settings.Rules {
		if r.Enabled && (r.Kind == "GEOIP" || r.Kind == "GEOSITE") {
			return nil, fmt.Errorf("Mihomo 拒绝配置，请检查第 %d 条及后续启用的 Geo 规则或订阅节点", i+1)
		}
	}
	return nil, errors.New("Mihomo 拒绝配置，请检查订阅节点")
}

func (s *service) launch(cfg map[string]any, dataDir string) error {
	path := filepath.Join(s.dir, "core.json")
	if err := writeJSON(path, cfg); err != nil {
		return errors.New("无法写入 Mihomo 运行配置")
	}
	if err := os.Remove(s.coreSocket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("无法清理 Mihomo 控制端")
	}
	cmd := exec.Command(s.binary, "-d", dataDir, "-f", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return errors.New("无法启动 Mihomo")
	}
	e := &engine{cmd: cmd, done: make(chan struct{}), started: time.Now()}
	s.active = e
	go func() { _ = cmd.Wait(); close(e.done) }()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		select {
		case <-e.done:
			return errors.New("Mihomo 在健康检查前退出")
		case <-time.After(100 * time.Millisecond):
		}
		var version struct{ Version string }
		var config struct {
			TProxy int `json:"tproxy-port"`
		}
		if coreRequest(s.coreSocket, http.MethodGet, "/version", "", &version) == nil && version.Version != "" &&
			coreRequest(s.coreSocket, http.MethodGet, "/configs", "", &config) == nil && config.TProxy == 17891 {
			if ownsListeners(e.cmd.Process.Pid) {
				e.version = version.Version
				return nil
			}
		}
	}
	return errors.New("Mihomo 控制端或透明代理监听未通过健康检查")
}

func ownsListeners(pid int) bool {
	fds, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
	inodes := map[string]bool{}
	for _, path := range fds {
		if value, err := os.Readlink(path); err == nil {
			inodes[value] = true
		}
	}
	for _, protocol := range []string{"tcp", "udp"} {
		state := map[string]string{"tcp": "0A", "udp": "07"}[protocol]
		listeners := map[string]bool{}
		for _, path := range []string{"/proc/net/" + protocol, "/proc/net/" + protocol + "6"} {
			table, _ := os.ReadFile(path)
			for _, line := range strings.Split(string(table), "\n") {
				fields := strings.Fields(line)
				if len(fields) > 9 && fields[3] == state && inodes["socket:["+fields[9]+"]"] {
					_, port, _ := strings.Cut(fields[1], ":")
					listeners[port] = true
				}
			}
		}
		if !listeners["45E3"] || !listeners["45E4"] {
			return false
		} // 17891, 17892
	}
	return true
}

type preflightError struct{ error }

func (s *service) stopCore() {
	if e := s.active; e != nil {
		_ = e.cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-e.done:
		case <-time.After(time.Second):
			_ = e.cmd.Process.Kill()
			<-e.done
		}
		s.active = nil
	}
	_ = os.Remove(s.coreSocket)
	_ = os.Remove(filepath.Join(s.dir, "core.json"))
}

func (s *service) stopRuntime() error {
	if buildMode != "full" {
		return nil
	}
	s.privateRuntime = nil
	var closeErr error
	if firewallBackend == "fw3" {
		closeErr = closePrivatePolicy(privateMarker)
	}
	s.stopCore()
	if closeErr != nil {
		return closeErr
	}
	return cleanupNetwork()
}

func (s *service) preflight(snapshot *Snapshot) (map[string]any, scope, error) {
	lan, err := lanScope(snapshot.Settings.Device)
	if err != nil {
		return nil, scope{}, err
	}
	lan.ports = snapshot.Settings.Ports
	lan.openAIQUIC = snapshot.Settings.OpenAIQUIC
	lan.router = snapshot.Settings.Router
	if snapshot.Settings.Tailscale {
		if !privateTunnelSupported() {
			return nil, scope{}, errors.New("此构建不支持 Tailscale 私网路径")
		}
		if (s.restoring || snapshot.Revision <= s.state.Revision) && snapshot.Private != nil {
			lan.private = snapshot.Private
			if lan.private.LAN != lan.iface || !slices.Contains(lan.private.Sources, lan.device+"/32") {
				return nil, scope{}, errors.New("LAN 接口或设备已变化，请重新预览私网路径")
			}
		} else {
			var remembered *privatePlan
			if active := s.state.Active; s.state.Enabled && active != nil && active.Settings.Tailscale &&
				active.Settings.Device == snapshot.Settings.Device {
				remembered = active.Private
			}
			lan.private, err = inspectPrivatePlan(lan, snapshot.Settings.Downstream, remembered)
			if err != nil {
				return nil, scope{}, err
			}
			if snapshot.Private != nil && !samePrivatePlan(snapshot.Private, lan.private) {
				return nil, scope{}, errors.New("下级子网或 Tailscale 设备已变化，请重新预览配置")
			}
		}
		if _, err := lan.private.rules(); err != nil {
			return nil, scope{}, err
		}
	}
	if err := lan.ports.validate(); err != nil {
		return nil, scope{}, err
	}
	if err := checkBridgeFilters(os.DirFS("/"), lan.iface); err != nil {
		return nil, scope{}, err
	}
	pid := -1
	if s.active != nil {
		pid = s.active.cmd.Process.Pid
	}
	if err := checkConflicts(pid, &lan); err != nil {
		return nil, scope{}, err
	}
	cfg, err := s.validate(snapshot)
	return cfg, lan, err
}

func (s *service) switchRuntime(snapshot *Snapshot) error {
	if snapshot == nil {
		if err := s.stopRuntime(); err != nil || firewallBackend != "fw3" {
			return err
		}
		return removePrivatePolicy(privateMarker)
	}
	cfg, lan, err := s.preflight(snapshot)
	if err != nil {
		return preflightError{err}
	}
	rules, err := lan.private.rules()
	if err != nil {
		return preflightError{err}
	}
	if lan.private != nil {
		if err := stagePrivatePolicy(privateMarker, rules); err != nil {
			return err
		}
	}
	if err := s.stopRuntime(); err != nil {
		return err
	}
	if err := prepareNetwork(lan); err != nil {
		return err
	}
	if err := setupRoutes(); err != nil {
		return err
	}
	if err := s.launch(cfg, s.dataDir(snapshot)); err != nil {
		return err
	}
	if err := checkConflicts(s.active.cmd.Process.Pid, &lan); err != nil {
		return err
	}
	if err := enableNetwork(lan); err != nil {
		return err
	}
	if firewallBackend == "fw3" {
		dumps, err := legacyDumps()
		if err != nil {
			return err
		}
		s.active.legacyRules, err = legacyFingerprint(dumps, lan.router)
		if err != nil {
			return err
		}
		var runtime *privateRuntime
		if lan.private != nil {
			expected, err := privateFingerprints(dumps["iptables"])
			if err != nil {
				return err
			}
			if err := legacyPrivateResources(dumps["iptables"], true); err != nil {
				return err
			}
			if err := legacyScopeConflict(dumps["iptables"], lan, true); err != nil {
				return err
			}
			if err := openPrivatePolicy(privateMarker, rules); err != nil {
				return err
			}
			runtime = &privateRuntime{
				lan: lan, downstream: snapshot.Settings.Downstream, rules: rules,
				expected: expected, firewall: privateFirewallDigest(dumps["iptables"]),
			}
		}
		if err := finishPrivatePolicy(privateMarker, rules); err != nil {
			return err
		}
		s.privateRuntime = runtime
	} else if lan.router {
		s.active.legacyRules, err = nftFingerprint()
	}
	if err == nil {
		snapshot.Private = lan.private
	}
	return err
}

func (s *service) record(stage string, err error) error {
	s.lastError = &failure{Stage: stage, Message: err.Error(), At: time.Now()}
	return err
}

func (s *service) save(state State) error {
	if err := writeJSON(s.statePath, state); err != nil {
		return errors.New("无法保存 Sailvia 配置")
	}
	s.state = state
	return nil
}

func (s *service) recoverRuntime(old *Snapshot, cause error) error {
	s.restoring = true
	err := s.transition(old)
	s.restoring = false
	if err == nil {
		if old == nil {
			return fmt.Errorf("%w，已退出接管", cause)
		}
		return fmt.Errorf("%w，已恢复配置 v%d", cause, old.Revision)
	}
	if old != nil && old.Settings.Tailscale {
		// Keep the required policy and saved intent when the proxy cannot
		// be restored. An explicit disable can remove the policy later.
		if err := s.stopRuntime(); err != nil {
			return fmt.Errorf("%w，上一配置恢复失败，清理代理失败；请检查私网策略", cause)
		}
		return fmt.Errorf("%w，上一配置恢复失败，已停止代理；私网策略未主动撤销", cause)
	}
	cleanupErr := s.transition(nil)
	disabled := s.state
	disabled.Enabled = false
	disabled.Revision++
	saveErr := s.save(disabled)
	if cleanupErr != nil || saveErr != nil {
		return fmt.Errorf("%w，回滚未完成，请检查 Sailvia 防火墙与配置状态", cause)
	}
	return fmt.Errorf("%w，上一配置恢复失败，已退出接管", cause)
}

func (s *service) apply(next State) error {
	var old *Snapshot
	if s.state.Enabled {
		old = s.state.Active
	}
	if !next.Enabled {
		// Do not restart capture on an explicit stop, even if cleanup or
		// persistence fails. Keep the failure visible for a retry.
		stopErr := s.transition(nil)
		if err := errors.Join(stopErr, s.save(next)); err != nil {
			return s.record("停用清理", err)
		}
		s.lastError = nil
		return nil
	}
	if err := s.transition(next.Active); err != nil {
		var rejected preflightError
		if errors.As(err, &rejected) {
			return s.record("应用前校验", rejected.error)
		}
		return s.record("应用 / 回滚", s.recoverRuntime(old, err))
	}
	if err := s.save(next); err != nil {
		return s.record("保存 / 回滚", s.recoverRuntime(old, err))
	}
	s.lastError = nil
	return nil
}

var upstreamSpecial = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("198.18.0.0/15"),
}

func subscriptionURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.HasSuffix(u.Host, ":") || strings.ContainsAny(raw, " \r\n\t\\") || len(raw) > 4096 {
		return nil, errors.New("请填写公开 HTTPS 订阅地址")
	}
	if u.Port() != "" {
		if p, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || p == 0 {
			return nil, errors.New("无效的 HTTPS 订阅端口")
		}
	}
	return u, nil
}

func publicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range upstreamSpecial {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func subscriptionDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range ips {
		if !publicAddr(ip) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("订阅主机无法访问")
}

func fetchSubscription(feed Feed) (Subscription, error) {
	u, err := subscriptionURL(feed.URL)
	if err != nil {
		return Subscription{}, err
	}
	transport := &http.Transport{DialContext: subscriptionDial, TLSHandshakeTimeout: 4 * time.Second}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 12 * time.Second, CheckRedirect: func(req *http.Request, previous []*http.Request) error {
		if len(previous) >= 4 || !strings.EqualFold(req.URL.Host, u.Host) {
			return errors.New("订阅重定向超出当前域名或次数限制")
		}
		_, err := subscriptionURL(req.URL.String())
		return err
	}}
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		return Subscription{}, errors.New("无效的 HTTPS 订阅地址")
	}
	if feed.UserAgent != "" {
		req.Header.Set("User-Agent", feed.UserAgent)
	}
	response, err := client.Do(req)
	if err != nil {
		return Subscription{}, errors.New("订阅下载失败，请检查地址、网络和有效期")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Subscription{}, fmt.Errorf("订阅下载失败（HTTP %d）", response.StatusCode)
	}
	blob, err := io.ReadAll(io.LimitReader(response.Body, maxInput+1))
	if err != nil || len(blob) > maxInput {
		return Subscription{}, errors.New("无法读取订阅内容或内容超过 4 MiB")
	}
	nodes, err := parseFeed(blob)
	if err != nil {
		return Subscription{}, err
	}
	remaining, expires := feedUsage(response.Header.Get("Subscription-Userinfo"))
	return Subscription{URL: u.String(), Nodes: nodes, Refreshed: time.Now(), Remaining: remaining, Expires: expires}, nil
}

func (s *service) stageSubscription(sub Subscription) (map[string]any, error) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, errors.New("无法创建订阅预览")
	}
	token := hex.EncodeToString(key[:])
	s.pending = &subscriptionPreview{subscription: sub, feed: Feed{ID: token[:16], URL: sub.URL, Name: "订阅 1", Schedule: Schedule{Week: 7, Interval: 1}}, token: token, revision: s.state.Revision, expires: time.Now().Add(2 * time.Minute)}
	return map[string]any{"token": token, "count": len(sub.Nodes), "revision": s.state.Revision}, nil
}
