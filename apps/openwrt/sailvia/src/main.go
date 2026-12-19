package main

import (
	"context"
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

// The E20C iStoreOS 22.03 package pins this at link time because its
// firmware uses firewall3. An RPC request or a persisted state cannot change it.
var buildMode = "full"

const previewOnlyMessage = "此构建仅用于 iStoreOS 22.03 界面预览，流量接管已锁定"

type input struct {
	Token    string   `json:"token"`
	Revision uint64   `json:"revision"`
	URL      string   `json:"url"`
	Settings Settings `json:"settings"`
	Node     string   `json:"node"`
}

type status struct {
	CaptureAvailable bool       `json:"captureAvailable"`
	PreferredNode    string     `json:"preferredNode"`
	Enabled          bool       `json:"enabled"`
	Running          bool       `json:"running"`
	Revision         uint64     `json:"revision"`
	ActiveRevision   uint64     `json:"activeRevision"`
	PreviousRevision uint64     `json:"previousRevision"`
	Settings         Settings   `json:"settings"`
	Nodes            []string   `json:"nodes"`
	Imported         bool       `json:"imported"`
	Refreshed        *time.Time `json:"refreshed"`
	Started          *time.Time `json:"started"`
	Version          string     `json:"version"`
	Conflict         string     `json:"conflict"`
	LastError        *failure   `json:"lastError"`
}

func (s *service) getStatus(diagnostics bool) status {
	view := status{
		CaptureAvailable: buildMode == "full",
		Enabled:          buildMode == "full" && s.state.Enabled, Running: s.active != nil,
		Revision: s.state.Revision, Settings: Settings{Default: "direct", Rules: []Rule{}},
		Nodes: nodeNames(s.state.Subscription.Nodes), Imported: s.state.Subscription.URL != "",
		LastError: s.lastError,
	}
	if slices.Contains(view.Nodes, s.state.PreferredNode) {
		view.PreferredNode = s.state.PreferredNode
	}
	if view.Imported {
		view.Refreshed = &s.state.Subscription.Refreshed
	}
	if s.state.Active != nil {
		view.Settings = s.state.Active.Settings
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
		if err := checkConflicts(pid); err != nil {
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
		next.PreferredNode = node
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
		return s.record("切换节点", errors.New("Mihomo 未确认切换"))
	}
	next := s.state
	next.Revision++
	snapshot := *old
	snapshot.Revision = next.Revision
	snapshot.Settings.Selected = node
	next.Active = &snapshot
	next.PreferredNode = node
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
	next := s.state
	next.Revision++
	switch method {
	case "inspect", "refresh":
		raw := in.URL
		if method == "refresh" {
			raw = next.Subscription.URL
		} else {
			s.pending = nil
		}
		sub, err := s.inspectSubscription(raw)
		if err != nil {
			return nil, err
		}
		if method == "inspect" {
			return s.stageSubscription(sub)
		}
		next.Subscription = sub
		if err := s.save(next); err != nil {
			return nil, s.record("订阅保存", err)
		}
		s.pending = nil
		s.lastError = nil
	case "import":
		pending := s.pending
		if pending == nil || pending.token != in.Token || pending.revision != in.Revision || time.Now().After(pending.expires) {
			return nil, errors.New("订阅预览已失效，请重新校验")
		}
		next.Subscription = pending.subscription
		if err := s.save(next); err != nil {
			return nil, s.record("订阅保存", err)
		}
		s.pending = nil
		s.lastError = nil
	case "preview", "apply":
		candidate := &Snapshot{Revision: next.Revision, Settings: in.Settings, Nodes: next.Subscription.Nodes}
		if method == "preview" {
			var err error
			if buildMode == "full" {
				_, _, err = s.preflight(candidate)
			} else if !validDevice(candidate.Settings.Device) {
				err = errors.New("请填写一台测试设备的 IPv4 地址")
			} else {
				_, err = s.validate(candidate)
			}
			if err != nil {
				return nil, s.record("应用前校验", err)
			}
			return map[string]any{"current": s.getStatus(false), "proposed": in.Settings, "revision": next.Revision}, nil
		}
		next.Previous, next.Active, next.Enabled = next.Active, candidate, true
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
	}
	Rule        string
	RulePayload string
	Chains      []string
	Start       *time.Time
	Upload      *uint64
	Download    *uint64
}

type connection struct {
	ID          string     `json:"id"`
	SourceIP    string     `json:"sourceIp"`
	SourcePort  string     `json:"sourcePort"`
	TargetHost  string     `json:"targetHost"`
	TargetIP    string     `json:"targetIp"`
	TargetPort  string     `json:"targetPort"`
	Protocol    string     `json:"protocol"`
	RuleType    string     `json:"ruleType"`
	RuleValue   string     `json:"ruleValue"`
	PolicyGroup string     `json:"policyGroup"`
	Exit        string     `json:"exit"`
	ExitKind    string     `json:"exitKind"`
	Start       *time.Time `json:"start"`
	Upload      *uint64    `json:"upload"`
	Download    *uint64    `json:"download"`
}

func normalizedIP(raw string) string {
	if ip, err := netip.ParseAddr(raw); err == nil {
		return ip.Unmap().String()
	}
	return ""
}

func explain(row coreConnection, device string, knownNodes []string) (connection, bool) {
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
	if slices.Contains(row.Chains, group) {
		c.PolicyGroup = group
	}
	if len(row.Chains) == 1 && row.Chains[0] == "DIRECT" {
		c.ExitKind, c.Exit = "direct", "DIRECT"
	} else if len(row.Chains) > 0 && slices.Contains(knownNodes, row.Chains[0]) {
		// Mihomo records the outbound adapter first and appends its selector.
		c.ExitKind, c.Exit = "proxy", row.Chains[0]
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
	names := nodeNames(s.state.Active.Nodes)
	for _, row := range snapshot.Connections {
		if normalized, ok := explain(row, s.state.Active.Settings.Device, names); ok {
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
	if err := decoder.Decode(&request); err != nil && err != io.EOF {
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
		if s.active != nil {
			select {
			case <-s.active.done:
				next := s.state
				next.Enabled = false
				next.Revision++
				stopErr := s.stopRuntime()
				saveErr := s.save(next)
				if stopErr != nil || saveErr != nil {
					s.record("运行监控", errors.New("Mihomo 已退出，清理接管或保存状态失败"))
				} else {
					s.record("运行监控", errors.New("Mihomo 已退出，已停止接管"))
				}
			default:
			}
		}
		s.mu.Unlock()
	}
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
		if err := cleanupNetwork(); err != nil {
			s.record("启动清理", err)
		}
	}
	if state, err := readState(s.statePath); err == nil {
		s.state = state
		if buildMode == "full" && state.Enabled && state.Active != nil {
			if err := s.transition(state.Active); err != nil {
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
	go func() { <-ctx.Done(); _ = server.Close() }()
	err = server.Serve(listener)
	s.mu.Lock()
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
		if err := cleanupNetwork(); err != nil {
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
