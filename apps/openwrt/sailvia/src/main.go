package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Locked previews and full trials are distinct builds, never an RPC setting.
var buildMode = "full"

const previewOnlyMessage = "此构建仅用于 iStoreOS 22.03 界面预览，流量接管已锁定"

type input struct {
	FeedID   string    `json:"feedId"`
	Name     string    `json:"name"`
	Schedule *Schedule `json:"schedule"`
	Token    string    `json:"token"`
	Revision uint64    `json:"revision"`
	URL      string    `json:"url"`
	Settings Settings  `json:"settings"`
	Node     string    `json:"node"`
}

type status struct {
	Feeds            []feedView   `json:"feeds"`
	NodeFeeds        []string     `json:"nodeFeeds"`
	Tests            []testView   `json:"tests"`
	HasDraft         bool         `json:"hasDraft"`
	Draft            *Settings    `json:"draft,omitempty"`
	Backend          string       `json:"backend"`
	PrivateTunnel    bool         `json:"privateTunnel"`
	TailscalePresent bool         `json:"tailscalePresent"`
	PrivatePlan      *privatePlan `json:"privatePlan,omitempty"`
	CaptureAvailable bool         `json:"captureAvailable"`
	ProtocolRules    bool         `json:"protocolRules"`
	PreferredNode    string       `json:"preferredNode"`
	Enabled          bool         `json:"enabled"`
	Running          bool         `json:"running"`
	Revision         uint64       `json:"revision"`
	ActiveRevision   uint64       `json:"activeRevision"`
	PreviousRevision uint64       `json:"previousRevision"`
	Settings         Settings     `json:"settings"`
	Nodes            []string     `json:"nodes"`
	Imported         bool         `json:"imported"`
	Refreshed        *time.Time   `json:"refreshed"`
	Started          *time.Time   `json:"started"`
	Version          string       `json:"version"`
	Conflict         string       `json:"conflict"`
	LastError        *failure     `json:"lastError"`
}

func (s *service) getStatus(diagnostics bool) status {
	view := status{
		Backend:          firewallBackend,
		PrivateTunnel:    privateTunnelSupported(),
		CaptureAvailable: buildMode == "full",
		ProtocolRules:    supportsProtocolRules(),
		Enabled:          buildMode == "full" && s.state.Enabled, Running: s.active != nil,
		Revision: s.state.Revision, Settings: Settings{Default: "direct", Rules: []Rule{}},
		Nodes: nodeNames(s.state.Subscription.Nodes), Imported: len(s.state.Feeds) > 0 || len(s.state.Subscription.Nodes) > 0,
		Feeds: []feedView{}, Tests: []testView{}, LastError: s.lastError,
	}
	if view.PrivateTunnel {
		iface, err := net.InterfaceByName(tailscaleDevice)
		view.TailscalePresent = err == nil && iface.Flags&net.FlagUp != 0
	}
	s.state.describeFeeds(&view)
	if s.state.Draft != nil {
		view.HasDraft = true
		if s.state.Active == nil {
			view.Settings = *s.state.Draft
		} else {
			view.Draft = s.state.Draft
		}
	}
	if slices.Contains(view.Nodes, s.state.PreferredNode) {
		view.PreferredNode = s.state.PreferredNode
	}
	if !s.state.Subscription.Refreshed.IsZero() {
		refreshed := s.state.Subscription.Refreshed
		view.Refreshed = &refreshed
	}
	if s.state.Active != nil {
		view.Settings = s.state.Active.Settings
		if s.state.Enabled {
			view.PrivatePlan = s.state.Active.Private
		}
		view.ActiveRevision = s.state.Active.Revision
	}
	if s.state.Previous != nil {
		view.PreviousRevision = s.state.Previous.Revision
	}
	if s.active != nil {
		view.Version = s.active.version
		view.Started = &s.active.started
	}
	if diagnostics && buildMode == "full" {
		pid := -1
		if s.active != nil {
			pid = s.active.cmd.Process.Pid
		}
		// Diagnostics has no unsaved device selection. Do not guess which
		// scope to reject: preview and apply check the proposed scope.
		if err := checkConflicts(pid, nil); err != nil {
			view.Conflict = err.Error()
		}
	}
	return view
}

func (s *service) changeSelection(node string) error {
	if buildMode != "full" || !s.state.Enabled {
		if !slices.Contains(nodeNames(s.state.Subscription.Nodes), node) {
			return errors.New("请选择已导入的有效节点")
		}
		next := s.state
		next.setPreferred(node)
		next.Revision++
		if err := s.save(next); err != nil {
			return s.record("保存出口", err)
		}
		s.lastError = nil
		return nil
	}
	if s.active == nil || s.state.Active == nil || !s.state.Enabled ||
		!slices.Contains(nodeNames(s.state.Active.Nodes), node) {
		return errors.New("请先应用包含所选节点的配置")
	}
	old := s.state.Active
	if old.Settings.Selected == node {
		return nil
	}
	selectNode := func(name string) error {
		body, _ := json.Marshal(map[string]string{"name": name})
		return coreRequest(s.coreSocket, http.MethodPut, "/proxies/"+url.PathEscape(group), string(body), nil)
	}
	if err := selectNode(node); err != nil {
		// The controller may have accepted the PUT before its reply timed out.
		// Restore the saved selection or restart with the previous snapshot.
		cause := errors.New("Mihomo 未确认切换")
		if old.Settings.Selected != "" && selectNode(old.Settings.Selected) == nil {
			return s.record("切换节点", cause)
		}
		return s.record("切换节点 / 回滚", s.recoverRuntime(old, cause))
	}
	next := s.state
	next.Revision++
	snapshot := *old
	snapshot.Revision = next.Revision
	snapshot.Settings.Selected = node
	next.Active = &snapshot
	next.setPreferred(node)
	next.Previous = old
	if err := s.save(next); err != nil {
		if old.Settings.Selected != "" && selectNode(old.Settings.Selected) == nil {
			return s.record("切换节点", err)
		}
		return s.record("切换节点 / 回滚", s.recoverRuntime(old, err))
	}
	s.lastError = nil
	return nil
}

func (s *service) handle(method string, in input) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return nil, errors.New("Sailvia 正在停止")
	}
	switch method {
	case "status":
		return s.getStatus(false), nil
	case "diagnostics":
		return s.getStatus(true), nil
	case "connections":
		return s.connections()
	}
	if buildMode != "full" {
		switch method {
		case "apply", "rollback", "disable":
			return nil, errors.New(previewOnlyMessage)
		}
	}
	if in.Revision != s.state.Revision {
		return nil, errors.New("配置已更新，请刷新页面后再试")
	}
	if s.readOnly {
		return nil, errors.New("现有配置无法安全读取，已禁止覆盖")
	}
	next := s.state
	next.Revision++
	switch method {
	case "inspect", "refresh":
		return s.loadFeed(method, in)
	case "editFeed", "removeFeed", "import":
		return s.manageFeed(method, in)
	case "saveDraft", "preview", "apply":
		if err := s.checkDraft(in.Settings); err != nil {
			return nil, err
		}
		candidate := &Snapshot{Revision: next.Revision, Settings: in.Settings, Nodes: next.Subscription.Nodes, Tests: next.Tests}
		if method == "saveDraft" {
			if _, err := s.validate(candidate); err != nil {
				return nil, s.record("规则校验", err)
			}
			next.Draft = &candidate.Settings
			if err := s.save(next); err != nil {
				return nil, s.record("保存规则", err)
			}
			s.lastError = nil
			break
		}
		if method == "preview" {
			s.privatePreview = nil
			var err error
			var lan scope
			if buildMode == "full" {
				_, lan, err = s.preflight(candidate)
			} else if !validDevice(candidate.Settings.Device) {
				err = errors.New("请填写一台测试设备的 IPv4 地址")
			} else {
				_, err = s.validate(candidate)
			}
			if err != nil {
				return nil, s.record("应用前校验", err)
			}
			data := map[string]any{"current": s.getStatus(false), "proposed": in.Settings, "revision": next.Revision, "privatePlan": lan.private}
			if lan.private != nil {
				candidate.Private = lan.private
				// Multiple previews can share a revision but show different plans.
				token := rand.Text()
				s.privatePreview = &privatePreview{snapshot: candidate, token: token}
				data["privateToken"] = token
			}
			return data, nil
		}
		if candidate.Settings.Tailscale {
			p := s.privatePreview
			if p == nil || in.Token != p.token || p.snapshot.Revision != next.Revision ||
				p.snapshot.Settings.Device != candidate.Settings.Device || p.snapshot.Settings.Downstream != candidate.Settings.Downstream {
				return nil, errors.New("请先预览 Tailscale 私网范围")
			}
			candidate.Private = p.snapshot.Private
			s.privatePreview = nil
		}
		next.Previous, next.Active, next.Enabled = next.Active, candidate, true
		next.Draft = nil
		next.PreferredNode = candidate.Settings.Selected
		if err := s.apply(next); err != nil {
			return nil, err
		}
	case "disable":
		next.Enabled = false
		if err := s.apply(next); err != nil {
			return nil, err
		}
	case "rollback":
		if next.Previous == nil {
			return nil, errors.New("没有上一份已应用的配置")
		}
		next.Active, next.Previous = next.Previous, next.Active
		next.Draft = nil
		next.PreferredNode = next.Active.Settings.Selected
		if !next.Enabled {
			if err := s.save(next); err != nil {
				return nil, s.record("回滚", err)
			}
		} else if err := s.apply(next); err != nil {
			return nil, err
		}
	case "select":
		if err := s.changeSelection(in.Node); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("未知操作")
	}
	return s.getStatus(false), nil
}

type coreConnection struct {
	ID       string
	Metadata struct {
		Type            string
		Network         string
		SourceIP        string
		SourcePort      string
		DestinationIP   string
		DestinationPort string
		Host            string
		SniffProtocol   string
	}
	Rule        string
	RulePayload string
	Chains      []string
	Start       *time.Time
	Upload      *uint64
	Download    *uint64
}

type connection struct {
	ID                  string     `json:"id"`
	SourceIP            string     `json:"sourceIp"`
	SourcePort          string     `json:"sourcePort"`
	RouterLocal         bool       `json:"routerLocal,omitempty"`
	TargetHost          string     `json:"targetHost"`
	TargetIP            string     `json:"targetIp"`
	TargetPort          string     `json:"targetPort"`
	Protocol            string     `json:"protocol"`
	ApplicationProtocol string     `json:"applicationProtocol,omitempty"`
	RuleType            string     `json:"ruleType"`
	RuleValue           string     `json:"ruleValue"`
	PolicyGroup         string     `json:"policyGroup"`
	FixedExit           bool       `json:"fixedExit,omitempty"`
	Exit                string     `json:"exit"`
	ExitKind            string     `json:"exitKind"`
	Start               *time.Time `json:"start"`
	Upload              *uint64    `json:"upload"`
	Download            *uint64    `json:"download"`
}

func normalizedIP(raw string) string {
	if ip, err := netip.ParseAddr(raw); err == nil {
		return ip.Unmap().String()
	}
	return ""
}

func explain(row coreConnection, device string, knownNodes []string) (connection, bool) {
	return explainWithTests(row, device, knownNodes, nil)
}

func explainWithTests(row coreConnection, device string, knownNodes []string, groups map[string]string) (connection, bool) {
	m := row.Metadata
	if row.ID == "" || !strings.EqualFold(m.Type, "tproxy") {
		return connection{}, false
	}
	source := normalizedIP(m.SourceIP)
	// A missing source cannot be verified as belonging to the selected device.
	if source == "" || source != device {
		return connection{}, false
	}
	c := connection{ID: row.ID, SourceIP: source, SourcePort: m.SourcePort, TargetHost: m.Host,
		TargetIP: normalizedIP(m.DestinationIP), TargetPort: m.DestinationPort,
		Protocol: strings.ToUpper(m.Network), RuleType: row.Rule, RuleValue: row.RulePayload,
		ExitKind: "unknown", Start: row.Start, Upload: row.Upload, Download: row.Download}
	switch m.SniffProtocol {
	case "http1", "http2":
		c.ApplicationProtocol = "HTTP"
	case "tls", "quic":
		c.ApplicationProtocol = strings.ToUpper(m.SniffProtocol)
	}
	for _, name := range row.Chains {
		if name == group {
			c.PolicyGroup = group
		} else if label := groups[name]; label != "" {
			c.PolicyGroup = label
		}
	}
	if len(row.Chains) == 1 && row.Chains[0] == "DIRECT" {
		c.ExitKind, c.Exit = "direct", "DIRECT"
	} else if len(row.Chains) > 0 && slices.Contains(knownNodes, row.Chains[0]) {
		// Mihomo records the outbound adapter first and appends its selector.
		c.ExitKind, c.Exit = "proxy", row.Chains[0]
		c.FixedExit = len(row.Chains) == 1
	}
	return c, true
}

func (s *service) connections() (any, error) {
	rows := make([]connection, 0)
	if s.active == nil || s.state.Active == nil || !s.state.Enabled {
		return map[string]any{"connections": rows, "available": false}, nil
	}
	var snapshot struct{ Connections []coreConnection }
	if err := coreRequest(s.coreSocket, http.MethodGet, "/connections", "", &snapshot); err != nil {
		return nil, errors.New("暂时无法读取 Mihomo 实时连接")
	}
	active := s.state.Active
	names := nodeNames(active.Nodes)
	groups := map[string]string{}
	for _, test := range active.Tests {
		id := speedID(test)
		if active.usesSpeed(id) {
			groups[speedPrefix+id] = displayName(test.Name, "测速组")
		}
	}
	local := map[string]bool{}
	if active.Settings.Router {
		addrs, _ := net.InterfaceAddrs()
		for _, a := range addrs {
			if ip, err := netip.ParsePrefix(a.String()); err == nil && ip.Addr().Is4() {
				local[ip.Addr().String()] = true
			}
		}
	}
	for _, row := range snapshot.Connections {
		source := normalizedIP(row.Metadata.SourceIP)
		router := local[source]
		device := active.Settings.Device
		if router {
			device = source
		}
		if normalized, ok := explainWithTests(row, device, names, groups); ok {
			normalized.RouterLocal = router
			rows = append(rows, normalized)
		}
	}
	slices.SortFunc(rows, func(a, b connection) int {
		if a.Start == nil && b.Start == nil {
			return 0
		}
		if a.Start == nil {
			return 1
		}
		if b.Start == nil {
			return -1
		}
		return b.Start.Compare(*a.Start)
	})
	return map[string]any{"connections": rows, "available": true}, nil
}

type result struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

func (s *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	method := strings.TrimPrefix(r.URL.Path, "/")
	// LuCI sends this metadata through the rpcd exec plugin. rpcd enforces
	// the ACL, so only the application parameters reach the service.
	var request struct {
		input
		RPCSession json.RawMessage `json:"ubus_rpc_session"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); (err != nil && err != io.EOF) || (err == nil && decoder.Decode(new(any)) != io.EOF) {
		_ = json.NewEncoder(w).Encode(result{Error: "请求格式无效"})
		return
	}
	data, err := s.handle(method, request.input)
	out := result{OK: err == nil, Data: data}
	if err != nil {
		out.Error = err.Error()
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (s *service) supervise(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		s.checkRuntime()
		s.mu.Unlock()
	}
}

// The private plane is independent of core listeners. Never auto-restart
// capture on a firewall reload, but keep monitoring approved private rules.
func (s *service) checkRuntime() {
	var dumps map[string]string
	var dumpErr error
	if firewallBackend == "fw3" && (s.active != nil || s.privateRuntime != nil) {
		dumps, dumpErr = legacyDumps()
	}
	if s.active != nil {
		if reason := s.checkCoreRuntime(dumps, dumpErr); reason != nil {
			next := s.state
			keepPrivate := next.Enabled && next.Active != nil && next.Active.Settings.Tailscale
			next.Enabled = keepPrivate
			next.Revision++
			var stopErr error
			if keepPrivate && s.privateRuntime != nil {
				s.stopCore()
				stopErr = cleanupLegacyCapture(true)
			} else {
				stopErr = s.stopRuntime()
			}
			saveErr := s.save(next)
			if stopErr != nil || saveErr != nil {
				s.record("运行监控", fmt.Errorf("%w，清理接管或保存状态失败", reason))
			} else if keepPrivate {
				s.record("运行监控", fmt.Errorf("%w，已停止代理；私网路径单独监控，请重新应用以恢复代理", reason))
			} else {
				s.record("运行监控", fmt.Errorf("%w，已停止接管", reason))
			}
		}
	}
	if p := s.privateRuntime; p != nil && s.state.Enabled {
		if err := p.reconcile(dumps["iptables"], dumpErr); err != nil {
			s.record("私网恢复", err)
		} else if s.lastError != nil && s.lastError.Stage == "私网恢复" {
			s.lastError = nil
		}
	}
}

func (s *service) checkCoreRuntime(dumps map[string]string, dumpErr error) error {
	select {
	case <-s.active.done:
		return errors.New("Mihomo 已退出")
	default:
	}
	router := s.state.Active != nil && s.state.Active.Settings.Router
	var fingerprint [32]byte
	var err error
	if firewallBackend == "fw3" {
		if dumpErr != nil {
			return dumpErr
		}
		fingerprint, err = legacyFingerprint(dumps, router)
	} else if router {
		fingerprint, err = nftFingerprint()
	} else {
		return nil
	}
	if err == nil && fingerprint != s.active.legacyRules {
		return errors.New("接管或端口保护规则已变更")
	}
	return err
}

func serve() error {
	if err := os.MkdirAll(runDir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(runDir, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(stateDir, 0700); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	s := &service{dir: runDir, statePath: filepath.Join(stateDir, "state.json"), coreSocket: filepath.Join(runDir, "mihomo.sock"), binary: core}
	s.transition = s.switchRuntime
	if buildMode == "full" {
		if err := s.stopRuntime(); err != nil {
			s.record("启动清理", err)
		}
	}
	if state, err := readState(s.statePath); err == nil {
		s.state = state
		if buildMode == "full" && state.Enabled && state.Active != nil {
			s.restoring = true
			err := s.transition(state.Active)
			s.restoring = false
			if err != nil && state.Active.Settings.Tailscale {
				s.record("启动私网路径", errors.Join(err, s.stopRuntime()))
			} else if err != nil {
				cause := s.recoverRuntime(nil, err)
				disabled := s.state
				disabled.Enabled = false
				disabled.Revision++
				if err := s.save(disabled); err != nil {
					cause = fmt.Errorf("%w，且停用状态无法保存", cause)
				}
				s.record("启动 / 退出接管", cause)
			}
		}
	} else {
		s.readOnly = true
		s.record("读取配置", errors.New("无法读取现有配置，请检查 Sailvia 状态文件"))
	}
	path := filepath.Join(runDir, "service.sock")
	_ = os.Remove(path)
	listener, err := net.Listen("unix", path)
	if err != nil {
		_ = s.stopRuntime()
		return err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		_ = s.stopRuntime()
		return err
	}
	server := &http.Server{Handler: s, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 48 * time.Second}
	go s.supervise(ctx)
	if buildMode == "full" {
		go s.runSchedule(ctx)
	}
	go func() { <-ctx.Done(); _ = server.Close() }()
	err = server.Serve(listener)
	s.mu.Lock()
	s.stopping = true
	stopErr := s.stopRuntime()
	s.mu.Unlock()
	if !errors.Is(err, http.ErrServerClosed) && err != nil {
		return err
	}
	return stopErr
}

func rpc(method string) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	blob, err := io.ReadAll(io.LimitReader(os.Stdin, (128<<10)+1))
	if err == nil && len(blob) <= 128<<10 {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/"+method, strings.NewReader(string(blob)))
		if err == nil {
			client := unixClient(filepath.Join(runDir, "service.sock"))
			client.Timeout = 45 * time.Second
			response, err := client.Do(req)
			if err == nil {
				defer response.Body.Close()
				_, _ = io.Copy(os.Stdout, response.Body)
				return
			}
		}
	}
	_ = json.NewEncoder(os.Stdout).Encode(result{Error: "Sailvia 后台暂时不可用，请重新加载状态"})
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "rpc" {
		rpc(os.Args[2])
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "cleanup" {
		if buildMode != "full" {
			return
		}
		var err error
		if firewallBackend == "fw3" {
			err = closePrivatePolicy(privateMarker)
		}
		if err == nil {
			err = cleanupNetwork()
		}
		if err == nil && firewallBackend == "fw3" {
			err = removePrivatePolicy(privateMarker)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "serve" {
		if err := serve(); err != nil {
			fmt.Fprintln(os.Stderr, "Sailvia 后台退出")
			os.Exit(1)
		}
		return
	}
	os.Exit(2)
}
