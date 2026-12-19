package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

func (st *State) setPreferred(name string) {
	st.PreferredNode = name
	if st.Draft != nil {
		draft := *st.Draft
		draft.Selected = name
		st.Draft = &draft
	}
}

func (r Rule) restricted() bool {
	if r.Kind == "IP-CIDR6" || (r.Inbound != "" && r.Inbound != "tproxy") ||
		(r.Network != "" && r.Network != "tcp" && r.Network != "udp" && r.Network != "tcp,udp") {
		return true
	}
	if r.Protocol != "" {
		_, valid := protocolPayload(r.Protocol)
		return !supportsProtocolRules() || !valid
	}
	return r.Limited
}

func (r Rule) protectedMatch() bool {
	return r.restricted() || r.Limited && r.Protocol != ""
}

func (s *service) checkDraft(cfg Settings) error {
	if cfg.Device != "" && !validDevice(cfg.Device) {
		return errors.New("请填写有效的测试设备 IPv4 地址")
	}
	if blob, err := json.Marshal(cfg); err != nil || len(blob) > 110<<10 {
		return errors.New("规则配置超过可保存的大小限制")
	}
	old := s.state.Draft
	if old == nil && s.state.Active != nil {
		old = &s.state.Active.Settings
	}
	if (s.state.PortLimit != nil && cfg.Ports != *s.state.PortLimit) || (old != nil && old.SystemGeo != cfg.SystemGeo) {
		return errors.New("端口范围或 Geo 数据来源已变化，请重新加载")
	}
	// Do not allow an older editor to strip an unsupported constraint,
	// even when the rest of the group was moved or assigned a new exit.
	type constraint struct{ kind, value, protocol, inbound, network string }
	key := func(r Rule) constraint { return constraint{r.Kind, r.Value, r.Protocol, r.Inbound, r.Network} }
	required := make(map[constraint]int)
	if old != nil {
		for _, r := range old.Rules {
			if r.protectedMatch() {
				required[key(r)]++
			}
		}
	}
	nodes := nodeNames(s.state.Subscription.Nodes)
	for i, r := range cfg.Rules {
		if r.protectedMatch() {
			required[key(r)]--
		}
		if r.Enabled && (r.restricted() || r.Exit == "off") {
			return fmt.Errorf("第 %d 条规则未指定出口或有不支持的附加条件", i+1)
		}
		if fixed, ok := strings.CutPrefix(r.Exit, "node:"); ok && !slices.Contains(nodes, fixed) {
			return fmt.Errorf("第 %d 条规则的固定节点不存在", i+1)
		}
		if len(r.Source) > 128 || strings.Contains(r.Source, "://") || len(r.Inbound)+len(r.Network)+len(r.Protocol) > 128 {
			return fmt.Errorf("第 %d 条规则的名称或条件无效", i+1)
		}
	}
	for _, n := range required {
		if n > 0 {
			return errors.New("草稿丢失了原有受限匹配或附加条件，请重新加载")
		}
	}
	return nil
}

// Called with the service lock held. Don't block health monitoring on slow
// downloads. Check revision again before using the fetched data.
func (s *service) loadFeed(method string, in input) (any, error) {
	if s.fetching {
		return nil, errors.New("已有订阅正在下载，请稍后再试")
	}
	s.state.upgradeSingleFeed()
	f, err := s.feedRequest(method, in)
	if err != nil {
		return nil, s.record("订阅更新", err)
	}
	if method == "inspect" {
		s.pending = nil
	}
	s.fetching = true
	s.mu.Unlock()
	sub, err := fetchSubscription(f)
	s.mu.Lock()
	s.fetching = false
	if s.stopping || s.state.Revision != in.Revision {
		return nil, errors.New("配置已更新，未保存本次下载")
	}
	if err != nil {
		return nil, s.record("订阅更新", err)
	}
	next, err := s.state.replaceFeed(f, &sub)
	if err != nil {
		return nil, s.record("订阅校验", err)
	}
	if _, err = s.validate(&Snapshot{Settings: Settings{Default: "direct"}, Nodes: next.Subscription.Nodes}); err != nil {
		return nil, s.record("订阅校验", err)
	}
	if method == "inspect" {
		view, err := s.stageSubscription(sub)
		if err == nil {
			s.pending.feed = f
		}
		return view, err
	}
	return s.saveFeeds(next)
}

func (s *service) manageFeed(method string, in input) (any, error) {
	next := s.state
	var err error
	if method == "import" {
		p := s.pending
		if p == nil || p.token != in.Token || p.revision != in.Revision || time.Now().After(p.expires) {
			return nil, errors.New("订阅预览已失效，请重新校验")
		}
		next, err = next.replaceFeed(p.feed, &p.subscription)
	} else {
		idx := next.feedIndex(in.FeedID)
		if idx < 0 {
			return nil, errors.New("请指定有效的订阅来源")
		}
		if method == "removeFeed" {
			for _, test := range next.Tests {
				if test.FeedID == in.FeedID {
					return nil, errors.New("该订阅关联了测速组，请先核对测速组")
				}
			}
			next, err = next.replaceFeed(next.Feeds[idx], nil)
		} else {
			next.Feeds = slices.Clone(next.Feeds)
			err = next.Feeds[idx].edit(in)
		}
	}
	if err != nil {
		return nil, err
	}
	return s.saveFeeds(next)
}

func (s *service) saveFeeds(next State) (any, error) {
	next.Revision++
	if err := s.save(next); err != nil {
		return nil, s.record("订阅保存", err)
	}
	s.pending = nil
	s.lastError = nil
	return s.getStatus(false), nil
}

// A timer updates the saved catalog only. Applying a change to traffic
// always requires a separate, explicit operation.
func (f Feed) due(now, boot, last time.Time) bool {
	p := f.Schedule
	if !last.Before(now.Truncate(time.Minute)) {
		return false
	}
	if p.Boot && last.IsZero() && f.Refreshed.Before(boot) {
		return true
	}
	if !p.Auto {
		return false
	}
	prev := last
	if f.Refreshed.After(prev) {
		prev = f.Refreshed
	}
	if p.Week == 8 {
		return p.Interval > 0 && now.Sub(prev) >= time.Duration(p.Interval)*time.Hour
	}
	return (p.Week == 7 || p.Week == int(now.Weekday())) && now.Hour() == p.Hour && now.Minute() == 0 && prev.Before(now.Truncate(time.Minute))
}

func (s *service) runSchedule(ctx context.Context) {
	boot := time.Now()
	last := map[string]time.Time{}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			feeds := slices.Clone(s.state.Feeds)
			s.mu.Unlock()
			for _, f := range feeds {
				if !f.due(now, boot, last[f.ID]) {
					continue
				}
				s.mu.Lock()
				i := s.state.feedIndex(f.ID)
				if buildMode == "full" && s.active != nil && s.state.Enabled && !s.stopping && !s.fetching && i >= 0 && s.state.Feeds[i].due(now, boot, last[f.ID]) {
					last[f.ID] = now
					_, _ = s.loadFeed("refresh", input{Revision: s.state.Revision, FeedID: f.ID})
				}
				s.mu.Unlock()
			}
		}
	}
}
