package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sailvia/internal/localdns"
)

const (
	localDNSStore  = "local-dns.json"
	localDNSError  = "独立解析器未通过检查；请确认 dnsmasq 可用，且 127.0.0.1:15385/15386 的 TCP 和 UDP 未被占用。"
	localDNSLocked = "此构建锁定本地 DNS 管理，不会启动解析器。"
)

func localDNSOptions(stateDir, runDir string) localdns.Options {
	return localdns.Options{
		StatePath: filepath.Join(stateDir, localDNSStore), RuntimeDir: runDir,
		Dnsmasq: "/usr/sbin/dnsmasq", Ports: [2]uint16{15385, 15386},
	}
}

type localDNSRuntime struct {
	mu      sync.Mutex // independent of the Mihomo/configuration mutex
	manager *localdns.Manager
	problem string
	closed  bool
}

type localDNSView struct {
	localdns.Snapshot
	Available bool   `json:"available"`
	Running   bool   `json:"running"`
	Captured  bool   `json:"captured"`
	Problem   string `json:"problem,omitempty"`
}

func newLocalDNS(opts localdns.Options) *localDNSRuntime {
	r := new(localDNSRuntime)
	manager, err := localdns.Open(opts)
	if err != nil {
		r.problem = "无法读取本地 DNS 状态；未覆盖原文件。"
		return r
	}
	r.manager = manager
	return r
}

func (r *localDNSRuntime) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.manager != nil {
		r.manager.Close()
	}
}

func (r *localDNSRuntime) view() localDNSView {
	out := localDNSView{Problem: r.problem}
	if r.manager != nil {
		out.Snapshot = r.manager.Snapshot()
		out.Running = r.manager.Running()
		out.Available = !r.closed
	}
	return out
}

func (r *localDNSRuntime) replay(ctx context.Context) error {
	if r.manager == nil || r.closed {
		return errors.New("本地 DNS 状态不可用。")
	}
	if err := r.manager.Replay(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r.problem = localDNSError
		return errors.New(r.problem)
	}
	r.problem = ""
	return nil
}

// DNS supervision doesn't take the core mutex or activate capture. The
// fixed interval bounds retries even after repeated failures at startup.
func (r *localDNSRuntime) supervise(ctx context.Context, every time.Duration) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for ctx.Err() == nil {
		r.mu.Lock()
		if r.closed || r.manager == nil {
			r.mu.Unlock()
			return
		}
		_ = r.replay(ctx)
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type localDNSRequest struct {
	Change     *localDNSChange `json:"change"`
	Check      *localDNSCheck  `json:"check"`
	Migration  *localDNSImport `json:"migration"`
	RPCSession json.RawMessage `json:"ubus_rpc_session"`
}

type localDNSChange struct {
	Revision *uint64           `json:"revision"`
	Enabled  *bool             `json:"enabled"`
	Records  []localdns.Record `json:"records"`
}

type localDNSCheck struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Transport string `json:"transport"`
}

type localDNSImport struct {
	Revision *uint64 `json:"revision"`
	Text     string  `json:"text"`
}

func isLocalDNSMethod(name string) bool {
	switch name {
	case "localDNSList", "localDNSApply", "localDNSProbe", "localDNSImportPreview", "localDNSReplay":
		return true
	}
	return false
}

func (s *service) serveLocalDNS(w http.ResponseWriter, req *http.Request, method string) {
	var in localDNSRequest
	if req.Method != http.MethodPost || !decodeRPCRequest(w, req, &in) {
		_ = json.NewEncoder(w).Encode(result{Error: "请求格式无效"})
		return
	}
	data, err := s.handleLocalDNS(req.Context(), method, in)
	out := result{OK: err == nil, Data: data}
	if err != nil {
		out.Error = err.Error()
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (s *service) handleLocalDNS(ctx context.Context, method string, in localDNSRequest) (any, error) {
	if buildMode != "full" {
		return nil, errors.New(localDNSLocked)
	}
	r := s.localDNS
	if r == nil {
		return nil, errors.New("本地 DNS 状态不可用。")
	}
	// When attached, serialize record writes against core preflight/apply
	// so both directions see committed settings. Packet dispatch takes neither lock.
	var reserved localDNSReservations
	var coreStateUnreadable, captured bool
	checkSettings := method == "localDNSApply" || method == "localDNSImportPreview"
	if s.captureDNS || checkSettings {
		s.mu.Lock()
		captured = s.dnsIngress != nil
		if checkSettings {
			reserved, coreStateUnreadable = localDNSReserved(s.state), s.readOnly || s.stopping
		}
		if s.captureDNS && method == "localDNSApply" {
			defer s.mu.Unlock()
		} else {
			s.mu.Unlock()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("Sailvia 正在停止。")
	}
	if (in.Change != nil) != (method == "localDNSApply") || (in.Check != nil) != (method == "localDNSProbe") ||
		(in.Migration != nil) != (method == "localDNSImportPreview") {
		return nil, errors.New("本地 DNS 请求格式无效。")
	}
	view := func() localDNSView {
		out := r.view()
		out.Captured = captured
		return out
	}
	if method == "localDNSList" {
		return view(), nil
	}
	if r.manager == nil {
		return nil, errors.New(r.problem)
	}
	switch method {
	case "localDNSApply":
		change := in.Change
		if change.Revision == nil || change.Enabled == nil || change.Records == nil {
			return nil, errors.New("本地 DNS 请求缺少修订号、启用状态或记录。")
		}
		if *change.Enabled && coreStateUnreadable {
			return nil, errors.New("无法核对现有 DNS 与代理配置，未启用独立解析器。")
		}
		if *change.Revision != r.manager.Snapshot().Revision {
			return nil, errors.New("本地 DNS 记录已更新；请重新加载后核对。")
		}
		records, err := checkLocalDNSRecords(r.manager, reserved, change.Records, *change.Enabled)
		if err != nil {
			return nil, err
		}
		if err := r.manager.Apply(ctx, *change.Revision, *change.Enabled, records); err != nil {
			// The previous state may still be healthy; do not overwrite the
			// running-state diagnosis with a rejected candidate's details.
			return nil, errors.New(localDNSError + " 未应用本次修改。")
		}
		r.problem = ""
		return view(), nil
	case "localDNSProbe":
		answer, err := r.manager.Probe(ctx, strings.TrimSpace(in.Check.Name), in.Check.Kind, in.Check.Transport)
		if err != nil {
			return nil, errors.New("请输入完整域名，并选择支持的查询类型和传输。")
		}
		return answer, nil
	case "localDNSImportPreview":
		if coreStateUnreadable {
			return nil, errors.New("无法核对现有 DNS 与代理配置，未完成导入预检。")
		}
		state := r.manager.Snapshot()
		if in.Migration.Revision == nil || *in.Migration.Revision != state.Revision {
			return nil, errors.New("本地 DNS 记录已更新；请重新加载后导入。")
		}
		added, err := parseLocalDNSImport(in.Migration.Text)
		if err != nil {
			return nil, err
		}
		return checkLocalDNSRecords(r.manager, reserved, append(state.Records, added...), true)
	case "localDNSReplay":
		if err := r.replay(ctx); err != nil {
			return nil, err
		}
		return view(), nil
	default:
		return nil, errors.New("本地 DNS 操作无效。")
	}
}

func parseLocalDNSImport(text string) ([]localdns.Record, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 64<<10 {
		return nil, errors.New("导入内容为空或超过 64 KiB。")
	}
	var out []localdns.Record
	if strings.HasPrefix(text, "[") {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&out); err != nil || dec.Decode(new(any)) != io.EOF {
			return nil, errors.New("本地 DNS JSON 导入格式无效。")
		}
	} else {
		for i, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			name, ip, ok := strings.Cut(line, "=")
			if !ok || len(out) >= 128 {
				return nil, fmt.Errorf("导入第 %d 行须为 域名=IPv4，最多 128 项。", i+1)
			}
			out = append(out, localdns.Record{Name: strings.TrimSpace(name), IPv4: strings.TrimSpace(ip)})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("没有要导入的记录。")
	}
	return out, nil
}

type localDNSReservations map[string]bool

func localDNSReserved(st State) localDNSReservations {
	out := make(localDNSReservations)
	add := func(name string) {
		name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
		if name != "" {
			out[name] = true
		}
	}
	addNodes := func(nodes []map[string]any) {
		for _, node := range nodes {
			if name, ok := node["server"].(string); ok {
				add(name)
			}
		}
	}
	addDNS := func(d *DNSSettings) {
		if d == nil {
			return
		}
		for _, entry := range d.Hosts {
			if host, _, ok := strings.Cut(entry, "="); ok {
				add(host)
			}
		}
		if u, err := url.Parse(d.Remote); err == nil {
			add(u.Hostname())
		}
		for _, node := range d.NodeResolvers {
			add(node.Match)
		}
	}
	addNodes(st.Subscription.Nodes)
	if st.Active != nil {
		addNodes(st.Active.Nodes)
		addDNS(st.Active.Settings.DNS)
	}
	if st.Draft != nil {
		addDNS(st.Draft.DNS)
	}
	return out
}

func checkLocalDNSRecords(manager *localdns.Manager, reserved localDNSReservations, in []localdns.Record, checkConflicts bool) ([]localdns.Record, error) {
	records, err := manager.CheckRecords(in)
	if err != nil {
		// The library's validation errors name only the input index.
		return nil, err
	}
	if !checkConflicts {
		return records, nil // an emergency disable cannot be blocked by DNS-policy changes
	}
	for i, record := range records {
		for suffix := record.Name; suffix != ""; {
			if (suffix == record.Name && reserved[suffix]) || reserved["+."+suffix] {
				return nil, fmt.Errorf("第 %d 项与现有静态解析、DoH 或代理节点域名冲突。", i+1)
			}
			_, suffix, _ = strings.Cut(suffix, ".")
		}
	}
	return records, nil
}

// The daemon's private runtime root is already 0700. A separate subtree is
// created only on full builds; no resolver starts without a committed enable.
func (s *service) startLocalDNS(ctx context.Context, stateDir string) {
	if buildMode != "full" {
		return
	}
	dir := filepath.Join(s.dir, "local-dns")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		s.localDNS = &localDNSRuntime{problem: "无法准备独立解析器的运行目录。"}
		return
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		s.localDNS = &localDNSRuntime{problem: "独立解析器的运行目录不是私有目录。"}
		return
	}
	opts := localDNSOptions(stateDir, dir)
	if s.captureDNS {
		opts.Fallback = dnsCoreFallback
	}
	s.localDNS = newLocalDNS(opts)
	if s.captureDNS && s.localDNS.manager != nil {
		// Read ownership even if the worker can't start. It can recover on
		// a later replay without sending managed A lookups to the core.
		_ = s.localDNS.replay(ctx)
	}
	go s.localDNS.supervise(ctx, 10*time.Second)
}
