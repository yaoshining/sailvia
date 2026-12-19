package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func nativeFixture(t *testing.T) State {
	t.Helper()
	st := State{Revision: 2, Origins: map[string]string{}, PreferredNode: "Self", Subscription: Subscription{Nodes: []map[string]any{{"name": "Self", "type": "http", "server": "manual.test", "port": 8443}}}}
	for i := range 6 {
		id := fmt.Sprint(i + 1)
		f := Feed{ID: id, Name: "Site " + id + "(https://private.test/secret)", URL: "https://private.test:5555/secret/" + id, UserAgent: "private-client", Schedule: Schedule{Auto: true, Week: 7, Hour: 8, Interval: 1}}
		next, err := st.replaceFeed(f, &Subscription{Nodes: subscriptionFixture(t)})
		if err != nil {
			t.Fatal(err)
		}
		st = next
	}
	st.Draft = &Settings{Default: "proxy", Selected: "Self", Rules: []Rule{
		{Source: "Work", Kind: "GEOSITE", Value: "lab", Exit: "node:Test HTTP (3)", Enabled: true},
		{Source: "Work", Kind: "DOMAIN", Value: "lab.test", Exit: "node:Test HTTP (3)", Enabled: true},
		{Source: "Other", Kind: "GEOIP", Value: "xy", Exit: "off"},
		{Source: "Scoped", Kind: "GEOSITE", Value: "scope", Exit: "node:Test HTTP", Limited: true, Protocol: "http tls quic", Inbound: "tproxy"},
	}}
	return st
}

func TestNativeFeedCatalog(t *testing.T) {
	t.Run("previous single source", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "state.json")
		prev := Subscription{URL: "https://feed.test/example", Nodes: subscriptionFixture(t), Refreshed: time.Now().UTC()}
		if err := writeJSON(path, State{Revision: 4, Subscription: prev}); err != nil {
			t.Fatal(err)
		}
		st, err := readState(path)
		if err != nil || st.Revision != 4 || st.Subscription.URL != "" || len(st.Feeds) != 1 ||
			st.Feeds[0].URL != prev.URL || !st.Feeds[0].Refreshed.Equal(prev.Refreshed) {
			t.Fatal("single-source upgrade lost its metadata")
		}
		for _, name := range nodeNames(prev.Nodes) {
			if st.Origins[name] != st.Feeds[0].ID || st.Origins[name] == "" {
				t.Fatal("upgraded subscription node became manual")
			}
		}
		if err = writeJSON(path, st); err != nil {
			t.Fatal(err)
		}
		again, err := readState(path)
		if err != nil || len(again.Feeds) != 1 || again.Feeds[0].ID != st.Feeds[0].ID {
			t.Fatal("upgraded feed did not survive reload")
		}
	})
	t.Run("refuse an incompatible private format", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		const previous = `{"Revision":1,"PrivateDraft":{"Nodes":[]}}`
		if err := os.WriteFile(path, []byte(previous), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readState(path); err == nil {
			t.Fatal("silently accepted unknown state fields")
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != previous {
			t.Fatal("incompatible state changed on disk")
		}
	})
	s := service{state: nativeFixture(t), statePath: filepath.Join(t.TempDir(), "state.json")}
	view := s.getStatus(false)
	if len(view.Nodes) != 13 || len(view.Feeds) != 6 || view.NodeFeeds[0] != "" || !view.HasDraft || view.ActiveRevision != 0 || view.Refreshed != nil {
		t.Fatal("incorrect totals or fabricated activity")
	}
	for i, f := range view.Feeds {
		if f.Count != 2 || f.Name != fmt.Sprintf("Site %d", i+1) || view.NodeFeeds[1+i*2] != f.ID {
			t.Fatal("incorrect membership")
		}
	}
	data, _ := json.Marshal(view)
	for _, private := range []string{"private.test", "secret", "private-client", "manual.test", "password", "https:"} {
		if strings.Contains(string(data), private) {
			t.Fatal("private feed data in RPC")
		}
	}
	old := s.state
	if _, err := s.handle("removeFeed", input{Revision: 2, FeedID: "3"}); err == nil {
		t.Fatal("removed a fixed exit")
	}
	if _, err := s.handle("editFeed", input{Revision: 2, FeedID: "2", Name: "Backup", Schedule: &Schedule{Week: 7, Hour: 10}}); err != nil {
		t.Fatal(err)
	}
	if old.Feeds[1].Name == "Backup" || s.state.Feeds[1].URL != old.Feeds[1].URL {
		t.Fatal("edit changed another snapshot or discarded the address")
	}
	if _, err := s.handle("removeFeed", input{Revision: 2, FeedID: "2"}); err == nil {
		t.Fatal("accepted stale revision")
	}
	if _, err := s.handle("removeFeed", input{Revision: 3, FeedID: "2"}); err != nil {
		t.Fatal(err)
	}
	loaded, err := readState(s.statePath)
	if err != nil || len(loaded.Feeds) != 5 || len(loaded.Subscription.Nodes) != 11 || loaded.Origins["Test HTTP (3)"] != "3" || loaded.Enabled || loaded.Active != nil || loaded.Draft.Device != "" {
		t.Fatal("wrong state after reload")
	}
	if _, err = s.handle("select", input{Revision: 4, Node: "Test SOCKS"}); err != nil || s.state.Draft.Selected != "Test SOCKS" || s.state.Draft.Rules[0].Exit != "node:Test HTTP (3)" {
		t.Fatal("default selection affected fixed exit")
	}
}

func TestNativeFeedReferences(t *testing.T) {
	st := nativeFixture(t)
	original, _ := json.Marshal(st)
	f := st.Feeds[2]
	nodes := subscriptionFixture(t)
	if _, err := st.replaceFeed(f, &Subscription{Nodes: nodes[1:]}); err == nil {
		t.Fatal("would lose fixed exit")
	}
	next, err := st.replaceFeed(f, &Subscription{Nodes: nodes[:1]})
	if err != nil || next.Origins["Test HTTP (3)"] != "3" || next.Origins["Test HTTP"] != "1" || next.Origins["Test SOCKS (3)"] != "" {
		t.Fatal("lost node identities")
	}
	after, _ := json.Marshal(st)
	if string(after) != string(original) {
		t.Fatal("mutated original")
	}
	st.Tests = []SpeedGroup{{Members: []string{"Test SOCKS (3)"}}}
	if _, err = st.replaceFeed(f, &Subscription{Nodes: nodes[:1]}); err == nil {
		t.Fatal("dangling group reference")
	}
	st.PreferredNode = "Test HTTP (6)"
	if _, err = st.replaceFeed(st.Feeds[5], nil); err == nil {
		t.Fatal("removed preferred node")
	}
}

func TestNativeDraftValidation(t *testing.T) {
	oldMode := buildMode
	buildMode = "visual-preview"
	defer func() { buildMode = oldMode }()
	dir := t.TempDir()
	s := service{dir: dir, binary: "/bin/true", state: nativeFixture(t), statePath: filepath.Join(dir, "state.json")}
	cfg := *s.state.Draft
	cfg.Rules = slices.Clone(cfg.Rules)
	if _, err := s.handle("saveDraft", input{Revision: 2, Settings: cfg}); err == nil || !strings.Contains(err.Error(), "geosite.dat") {
		t.Fatal("missing Geo file")
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), []byte("test stub"), 0600); err != nil {
		t.Fatal(err)
	}
	// A stub tests the storage path only; TestMihomoValidation and the
	// isolated traffic lab separately exercise the real core and Geo assets.
	script := filepath.Join(dir, "stub")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s.binary = script
	if _, err := s.handle("saveDraft", input{Revision: 2, Settings: cfg}); err != nil {
		t.Fatal(err)
	}
	st, err := readState(s.statePath)
	if err != nil || st.Revision != 3 || st.Active != nil || st.Draft == nil || st.Draft.Device != "" || !slices.Equal(st.Draft.Rules, cfg.Rules) {
		t.Fatal("draft lost or applied")
	}
	next := cfg
	next.Rules = slices.Clone(cfg.Rules)
	for _, i := range []int{2, 3} {
		next.Rules[i].Enabled = true
		if _, err := s.handle("saveDraft", input{Revision: 3, Settings: next}); err == nil {
			t.Fatal("expanded scope of disabled condition")
		}
		next.Rules[i].Enabled = false
	}
	next.Rules[3].Limited = false
	next.Rules[3].Protocol = ""
	next.Rules[3].Inbound = ""
	next.Rules[3].Enabled = true
	if s.checkDraft(next) == nil {
		t.Fatal("allowed an editor to drop traffic conditions")
	}
	result, err := buildConfig(cfg, st.Subscription.Nodes, dir, "")
	if err != nil || !slices.Equal(result["rules"].([]string), []string{"GEOSITE,lab,Test HTTP (3)", "DOMAIN,lab.test,Test HTTP (3)", "MATCH," + group}) {
		t.Fatal("changed order or disabled matches")
	}
	s.state.PortLimit = &PortScope{TCP: "80,443", UDPBypass: "443"}
	if s.checkDraft(cfg) == nil {
		t.Fatal("saving the draft widened the original port scope")
	}
	cfg.Ports = *s.state.PortLimit
	cfg.SystemGeo = true
	if s.checkDraft(cfg) == nil {
		t.Fatal("saving the draft silently changed the Geo data source")
	}
	cfg.SystemGeo = false
	if err := s.checkDraft(cfg); err != nil {
		t.Fatal(err)
	}
	s.readOnly = true
	if _, err = s.handle("saveDraft", input{Revision: 3, Settings: cfg}); err == nil {
		t.Fatal("overwrote incompatible state")
	}
}

func TestFeedScheduleAndLimits(t *testing.T) {
	today := time.Date(2026, 4, 20, 8, 0, 25, 0, time.Local)
	f := Feed{Schedule: Schedule{Auto: true, Week: 7, Hour: 8}}
	boot := today.Add(-time.Hour)
	if !f.due(today, boot, time.Time{}) || f.due(today, boot, today.Add(-time.Second)) || f.due(today.Add(time.Hour), boot, time.Time{}) {
		t.Fatal("daily schedule")
	}
	f.Schedule.Week = 8
	f.Schedule.Interval = 2
	if f.due(today, boot, boot) || !f.due(today.Add(time.Hour), boot, boot) {
		t.Fatal("interval schedule")
	}
	f.Schedule = Schedule{Boot: true}
	if !f.due(today, boot, time.Time{}) || f.due(today.Add(time.Hour), boot, today) {
		t.Fatal("boot schedule")
	}
	for _, u := range []string{"http://e.test", "https://e.test:0/", "https://e.test:65536", "https://me@e.test", "https://e.test/#secret"} {
		if _, err := subscriptionURL(u); err == nil {
			t.Fatal("invalid source accepted")
		}
	}
	if _, err := subscriptionURL("https://feed.test:5555/sub"); err != nil {
		t.Fatal(err)
	}
	if left, expiry := feedUsage("upload=20; download=4; total=1073741848; expire=1786700000; url=secret"); left != "1.00 GB" || expiry == "" {
		t.Fatal("missing usage")
	}
}
