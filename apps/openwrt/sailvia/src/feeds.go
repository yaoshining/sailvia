package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Schedule uses router local time. 0..6 are weekdays, 7 daily, 8 hourly intervals.
type Schedule struct {
	Auto     bool `json:"auto"`
	Boot     bool `json:"boot"`
	Week     int  `json:"week"`
	Hour     int  `json:"hour"`
	Interval int  `json:"interval"`
}

// Feed and SpeedGroup are private state, never RPC result types. IDs do not
// depend on the address, display name, or position in the list.
type Feed struct {
	ID, Name, URL, UserAgent string
	Schedule                 Schedule
	Remaining, Expires       string
	Refreshed                time.Time
	AllowInsecure            bool
	// Preserve provider-specific format/filter preferences without exposing
	// them to LuCI or forwarding any untrusted fields into the core config.
	Preferences map[string]string `json:",omitempty"`
	Aliases     map[string]string `json:",omitempty"`
}

type SpeedGroup struct {
	Name, FeedID, URL, Interval, Tolerance, Idle string
	Members                                      []string
}

type feedView struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Count     int        `json:"count"`
	Schedule  Schedule   `json:"schedule"`
	Insecure  int        `json:"insecure"`
	Remaining string     `json:"remaining,omitempty"`
	Expires   string     `json:"expires,omitempty"`
	Refreshed *time.Time `json:"refreshed,omitempty"`
}

type testView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Count      int    `json:"count"`
	FeedID     string `json:"feedId"`
	Configured bool   `json:"configured"`
}

var (
	trafficText = regexp.MustCompile(`(?i)^\d{1,12}(\.\d{1,4})?\s*[kmgtpe]?i?b$`)
	unsafeLabel = regexp.MustCompile(`(?i)(https?://|://|[?&][^ ]*=|@|[/\\]|[[:cntrl:]])`)
)

func safeNodeLabel(name string, node map[string]any) bool {
	if strings.Contains(name, "://") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	for _, key := range []string{"server", "uuid", "password"} {
		if value, ok := node[key].(string); ok && len(value) >= 6 && strings.Contains(name, value) {
			return false
		}
	}
	return true
}

func displayName(name, fallback string) string {
	if m := unsafeLabel.FindStringIndex(name); m != nil {
		name = strings.TrimRight(name[:m[0]], " (:（[")
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 128 {
		return fallback
	}
	return name
}

func (st State) checkCatalog() error {
	bad := errors.New("订阅或节点目录无效")
	if len(st.Subscription.Nodes) > maxNodes || len(st.Feeds) > 32 || len(st.Feeds) > 0 && st.Subscription.URL != "" {
		return bad
	}
	ids := map[string]bool{}
	for _, f := range st.Feeds {
		if f.ID == "" || ids[f.ID] || f.URL == "" {
			return bad
		}
		ids[f.ID] = true
	}
	names := map[string]bool{}
	for _, n := range st.Subscription.Nodes {
		name, ok := n["name"].(string)
		if !ok || name == "" || names[name] || !safeNodeLabel(name, n) {
			return bad
		}
		names[name] = true
	}
	for name, id := range st.Origins {
		if !names[name] || !ids[id] {
			return bad
		}
	}
	return nil
}

func (s *State) upgradeSingleFeed() {
	sub := &s.Subscription
	if sub.URL == "" || len(s.Feeds) != 0 {
		return
	}
	s.Feeds = []Feed{{ID: "first", Name: "订阅 1", URL: sub.URL, Schedule: Schedule{Week: 7, Interval: 1}, Refreshed: sub.Refreshed}}
	s.Origins = map[string]string{}
	for _, name := range nodeNames(sub.Nodes) {
		s.Origins[name] = "first"
	}
	sub.URL = ""
}

func (st State) describeFeeds(view *status) {
	byID := map[string]int{}
	for i, f := range st.Feeds {
		row := feedView{ID: f.ID, Name: displayName(f.Name, fmt.Sprintf("订阅 %d", i+1)), Schedule: f.Schedule}
		if !f.Refreshed.IsZero() {
			row.Refreshed = &f.Refreshed
		}
		if trafficText.MatchString(f.Remaining) {
			row.Remaining = f.Remaining
		}
		if _, err := time.Parse("2006-01-02", f.Expires); err == nil {
			row.Expires = f.Expires
		}
		byID[f.ID] = i
		view.Feeds = append(view.Feeds, row)
	}
	view.NodeFeeds = make([]string, len(view.Nodes))
	for i, name := range view.Nodes {
		id := st.Origins[name]
		if k, ok := byID[id]; ok {
			view.NodeFeeds[i] = id
			view.Feeds[k].Count++
			if st.Subscription.Nodes[i]["skip-cert-verify"] == true {
				view.Feeds[k].Insecure++
			}
		}
	}
	for i, test := range st.Tests {
		id := speedID(test)
		configured := false
		if active := st.Active; view.Running && active != nil {
			configured = active.usesSpeed(id)
		}
		view.Tests = append(view.Tests, testView{ID: id, Name: displayName(test.Name, fmt.Sprintf("测速组 %d", i+1)),
			Count: len(test.Members), FeedID: test.FeedID, Configured: configured})
	}
}

func (st State) feedIndex(id string) int {
	return slices.IndexFunc(st.Feeds, func(f Feed) bool { return f.ID == id })
}

func (f *Feed) edit(in input) error {
	name := strings.TrimSpace(in.Name)
	if name != "" && name != displayName(f.Name, "") {
		if len(name) > 128 || unsafeLabel.MatchString(name) {
			return errors.New("请使用简短的订阅备注，不要填写链接或凭据")
		}
		f.Name = name
	}
	if in.Schedule != nil {
		p := *in.Schedule
		if p.Interval == 0 && p.Week != 8 {
			p.Interval = 1
		}
		if p.Week < 0 || p.Week > 8 || p.Hour < 0 || p.Hour > 23 || p.Interval < 1 || p.Interval > 24 {
			return errors.New("订阅更新时间无效")
		}
		f.Schedule = p
	}
	return nil
}

func (s *service) feedRequest(method string, in input) (Feed, error) {
	idx := s.state.feedIndex(in.FeedID)
	if method == "refresh" && in.FeedID == "" && len(s.state.Feeds) == 1 {
		idx = 0
	}
	var f Feed
	if idx >= 0 {
		f = s.state.Feeds[idx]
		if method == "refresh" {
			return f, nil
		}
	} else if method == "inspect" && in.FeedID == "" {
		if len(s.state.Feeds) >= 32 {
			return f, errors.New("最多可以添加 32 条订阅")
		}
		var id [8]byte
		if _, err := rand.Read(id[:]); err != nil {
			return f, errors.New("无法创建订阅编号")
		}
		f = Feed{ID: hex.EncodeToString(id[:]), Name: fmt.Sprintf("订阅 %d", len(s.state.Feeds)+1), Schedule: Schedule{Week: 7, Interval: 1}}
	} else {
		return f, errors.New("请指定有效的订阅来源")
	}
	if err := f.edit(in); err != nil {
		return f, err
	}
	u, err := subscriptionURL(in.URL)
	if err != nil {
		return f, err
	}
	f.URL = u.String()
	for _, prev := range s.state.Feeds {
		if prev.ID != f.ID && prev.URL == f.URL {
			return f, errors.New("已存在相同的订阅地址")
		}
	}
	return f, nil
}

func uniqueNodeName(base string, used map[string]bool) string {
	name := base
	for i := 2; used[name]; i++ {
		suffix := fmt.Sprintf(" (%d)", i)
		for len(base)+len(suffix) > 128 {
			_, size := utf8.DecodeLastRuneInString(base)
			base = base[:len(base)-size]
		}
		name = base + suffix
	}
	return name
}

// Construct a replacement without mutating any slice or map in live state.
// Preserve per-source aliases, including collisions with manually added nodes.
func (st State) replaceFeed(f Feed, sub *Subscription) (State, error) {
	st.Feeds = slices.Clone(st.Feeds)
	idx := st.feedIndex(f.ID)
	origins := maps.Clone(st.Origins)
	if origins == nil {
		origins = map[string]string{}
	}
	used := map[string]bool{}
	nodes := make([]map[string]any, 0, len(st.Subscription.Nodes))
	for _, node := range st.Subscription.Nodes {
		name := node["name"].(string)
		if f.ID != "" && origins[name] == f.ID {
			delete(origins, name)
			continue
		}
		used[name] = true
		nodes = append(nodes, node)
	}
	if sub == nil {
		if idx < 0 {
			return st, errors.New("订阅已不存在")
		}
		st.Feeds = slices.Delete(st.Feeds, idx, idx+1)
	} else {
		if len(sub.Nodes) == 0 || len(nodes)+len(sub.Nodes) > maxNodes {
			return st, errors.New("订阅为空或合计超过 1024 个节点")
		}
		aliases := map[string]string{}
		for _, src := range sub.Nodes {
			base := src["name"].(string)
			name := f.Aliases[base]
			if name == "" {
				name = uniqueNodeName(base, used)
			}
			if used[name] {
				return st, errors.New("订阅节点重名，请核对节点备注")
			}
			node := maps.Clone(src)
			if name != base {
				aliases[base] = name
			}
			node["name"] = name
			nodes = append(nodes, node)
			origins[name] = f.ID
			used[name] = true
		}
		f.Aliases = aliases
		f.Refreshed = sub.Refreshed
		f.Remaining, f.Expires = sub.Remaining, sub.Expires
		if idx < 0 {
			st.Feeds = append(st.Feeds, f)
		} else {
			st.Feeds[idx] = f
		}
	}
	if err := st.checkReferences(used); err != nil {
		return st, err
	}
	st.Origins = origins
	st.Subscription = Subscription{Nodes: nodes}
	for _, row := range st.Feeds {
		if row.Refreshed.After(st.Subscription.Refreshed) {
			st.Subscription.Refreshed = row.Refreshed
		}
	}
	return st, nil
}

func (st State) checkReferences(used map[string]bool) error {
	if st.PreferredNode != "" && !used[st.PreferredNode] {
		return errors.New("订阅变更会移除已选择的默认节点，请先更换出口")
	}
	for _, test := range st.Tests {
		for _, name := range test.Members {
			if !used[name] {
				return errors.New("订阅变更会移除测速组中的节点，已保留原配置")
			}
		}
	}
	settings := st.Draft
	if settings == nil && st.Active != nil {
		settings = &st.Active.Settings
	}
	if settings == nil {
		return nil
	}
	if settings.Selected != "" && !used[settings.Selected] {
		return errors.New("配置仍引用本次要移除的默认节点")
	}
	for i, r := range settings.Rules {
		if name, fixed := strings.CutPrefix(r.Exit, "node:"); fixed && !used[name] {
			return fmt.Errorf("第 %d 条规则仍引用本次要移除的固定节点", i+1)
		}
	}
	if settings.DNS != nil {
		for i, r := range settings.DNS.Routes {
			if name, fixed := strings.CutPrefix(r.Exit, "node:"); fixed && !used[name] {
				return fmt.Errorf("第 %d 项 DNS 分流仍引用本次要移除的固定节点", i+1)
			}
		}
	}
	return nil
}

// Parse only the standard numeric metadata. Never reflect arbitrary provider
// headers, redirect locations or query strings into LuCI.
func feedUsage(header string) (string, string) {
	fields := map[string]uint64{}
	for _, item := range strings.Split(header, ";") {
		key, val, ok := strings.Cut(strings.TrimSpace(item), "=")
		if n, err := strconv.ParseUint(strings.TrimSpace(val), 10, 63); ok && err == nil {
			fields[strings.TrimSpace(key)] = n
		}
	}
	var remaining, expires string
	if n := fields["expire"]; n > 0 && n <= 253402300799 {
		expires = time.Unix(int64(n), 0).Format("2006-01-02")
	}
	if n := fields["total"]; n > 0 {
		used := fields["upload"] + fields["download"]
		remaining = fmt.Sprintf("%.2f GB", float64(n-min(n, used))/float64(1<<30))
	}
	return remaining, expires
}
