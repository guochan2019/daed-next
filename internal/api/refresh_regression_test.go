package api

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"daed-next/internal/daemon"
	"daed-next/internal/model"
	"daed-next/internal/ruleset"
)

func TestManualSubscriptionRefreshPreservesNodeOrder(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	const a = "trojan://example@192.0.2.1:443#A"
	const b = "trojan://example@192.0.2.2:443#B"
	const c = "trojan://example@192.0.2.3:443#C"
	refresh := func(body string) {
		t.Helper()
		resp := doJSON(t, h, "POST", "/api/v1/subscriptions/parse", map[string]string{
			"id": "extra", "tag": "extra", "rawContent": body,
		}, nil)
		if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"ok":true`) {
			t.Fatalf("refresh failed: %d %s", resp.Code, resp.Body)
		}
	}

	s.state.Subscriptions = []model.Subscription{{ID: "other", Tag: "other", Enabled: true}}
	s.state.Nodes = nil
	s.state.Groups = []model.Group{{Name: "proxy", Enabled: true, Policy: "fixed", FixedIndex: 0}}
	s.state.Routing = model.RoutingConfig{Mode: "visual", Fallback: "proxy"}
	refresh(a + "\n" + b)
	first, second := s.state.Nodes[0], s.state.Nodes[1]
	second.Enabled = false
	manual := model.Node{ID: "manual", Tag: "manual", Enabled: true, URI: "trojan://example@192.0.2.4:443#manual"}
	other := model.Node{ID: "other", Tag: "other", SubID: "other", SubTag: "other", Enabled: true, URI: "trojan://example@192.0.2.5:443#other"}
	original := []model.Node{first, manual, second, other}
	s.state.Nodes = slices.Clone(original)
	config := s.renderConfig(s.state)

	refresh(a + "\n" + b)
	if !slices.Equal(s.state.Nodes, original) || s.renderConfig(s.state) != config {
		t.Fatal("unchanged refresh moved a node or changed the fixed-index configuration")
	}
	refresh(a + "\n" + b + "\n" + c)
	if len(s.state.Nodes) != 5 || !slices.Equal(s.state.Nodes[:4], original) || s.state.Nodes[4].URI != c {
		t.Fatal("new node should be appended after existing positions")
	}
	refresh(b)
	if !slices.Equal(s.state.Nodes, []model.Node{second, manual, other}) {
		t.Fatal("shrinking the subscription lost node settings or displaced other sources")
	}
}

func TestScheduledSubscriptionNoOp(t *testing.T) {
	// Supply an HTTP transcript locally. No provider is contacted.
	dir := t.TempDir()
	script := `#!/bin/sh
cat >/dev/null
printf 'HTTP/1.1 200 OK\r\nSubscription-Userinfo: total=12345\r\n\r\n%s' "$TEST_BODY"
`
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	s, _, _, cfg := newTestServer(t)
	sub := model.Subscription{ID: "extra", Tag: "extra", URL: "https://192.0.2.1/list", Enabled: true, AutoUpdateHours: 1}
	s.state.Subscriptions = append(s.state.Subscriptions, sub)
	body := "trojan://example@edge.example:443#test"
	t.Setenv("TEST_BODY", body)
	nodes, _, err := parseFetchedBody(body, sub.ID, sub.Tag, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// Keep another subscription after this one to expose spurious reordering.
	s.state.Nodes = append(nodes, s.state.Nodes...)
	original := s.state.Clone()
	if err := s.mgr.WriteConfigFile(s.renderConfig(original)); err != nil {
		t.Fatal(err)
	}
	applied := func() int {
		n := 0
		for _, l := range s.mgr.Logs() {
			if strings.Contains(l.Message, "配置已应用 (Mock Engine)") {
				n++
			}
		}
		return n
	}
	idx := len(s.state.Subscriptions) - 1
	before := applied()
	for i := 0; i < 2; i++ {
		if !s.refreshSingleSubBackground(s.state.Subscriptions[idx]) {
			t.Fatal("refresh failed")
		}
	}
	if n := applied() - before; n != 0 {
		t.Errorf("two identical background refreshes produced %d applications", n)
	}
	if !slices.Equal(original.Nodes, s.state.Nodes) {
		t.Error("unchanged source moved nodes")
	}
	if got := s.state.Subscriptions[idx]; got.TotalTrafficBytes != 12345 || got.UpdatedAt == "" {
		t.Error("lost subscription metadata")
	}
	// Do not incidentally publish other pending settings.
	s.state.Global.LogLevel = "trace"
	if !s.refreshSingleSubBackground(s.state.Subscriptions[idx]) {
		t.Fatal("metadata refresh failed")
	}
	if disk, err := os.ReadFile(cfg); err != nil || string(disk) != s.renderConfig(original) {
		t.Error("unrelated config changed")
	}
	s.state.Global.LogLevel = original.Global.LogLevel
	before = applied()
	stale := s.state.Subscriptions[idx]
	s.state.Subscriptions[idx].AutoUpdateHours = 0
	if s.refreshSingleSubBackground(stale) || applied() != before {
		t.Error("disabled subscription schedule still applied a stale response")
	}
	s.state.Subscriptions[idx].AutoUpdateHours = stale.AutoUpdateHours
	t.Setenv("TEST_BODY", "trojan://example@changed.example:443#test")
	if !s.refreshSingleSubBackground(s.state.Subscriptions[idx]) || applied() != before+1 {
		t.Error("real changes must apply once")
	}
	if disk, err := os.ReadFile(cfg); err != nil || !strings.Contains(string(disk), "changed.example") {
		t.Error("new endpoint not applied")
	}
}

func TestScheduledRuleSetNoOp(t *testing.T) {
	s, _, _, _ := newTestServer(t)
	s.state.RuleSets = []model.RuleSet{{ID: "test", Tag: "test", Enabled: true, URL: "https://example.org/list", Format: "auto", AutoUpdateHours: 1}}
	content := "example.org\n1.1.1.1"
	s.ruleFetch = func(context.Context, model.RuleSet) (ruleset.Result, error) {
		return ruleset.Parse(strings.NewReader(content), "auto")
	}
	s.updateDueRuleSets(time.Now())
	stat := func(name string) os.FileInfo {
		info, err := os.Stat(filepath.Join(s.mgr.GeoDataDir(), name))
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	site, ip := stat(daemon.SiteAsset), stat(daemon.IPAsset)
	s.state.RuleSets[0].LastUpdatedAt = ""
	s.updateDueRuleSets(time.Now())
	if s.state.RuleSets[0].LastUpdatedAt == "" {
		t.Error("no metadata update")
	}
	if !os.SameFile(site, stat(daemon.SiteAsset)) || !os.SameFile(ip, stat(daemon.IPAsset)) {
		t.Error("identical rules replaced live assets")
	}
	content = "example.org\n8.8.8.8"
	s.updateDueRuleSets(time.Now().Add(2 * time.Hour))
	if os.SameFile(ip, stat(daemon.IPAsset)) {
		t.Error("IP-only change skipped")
	}
	if err := os.Remove(filepath.Join(s.mgr.GeoDataDir(), daemon.SiteAsset)); err != nil {
		t.Fatal(err)
	}
	s.updateDueRuleSets(time.Now().Add(2 * time.Hour))
	if stat(daemon.SiteAsset).Size() == 0 {
		t.Error("missing database not restored")
	}
}
