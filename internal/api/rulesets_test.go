package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daed-next/internal/daemon"
	"daed-next/internal/model"
	"daed-next/internal/ruleset"
)

func TestRuleSetsLifecycle(t *testing.T) {
	s, h, _, cfg := newTestServer(t)
	inputs := map[string]string{"ai": "full:openai.com\n1.2.3.4\nunsupported,field", "lan_test": "+.example.org\n2001:db8::/32"}
	s.ruleFetch = func(ctx context.Context, r model.RuleSet) (ruleset.Result, error) {
		return ruleset.Parse(strings.NewReader(inputs[r.Tag]), r.Format)
	}
	cfgBefore, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	post := func(action string, payload any, want int) {
		t.Helper()
		r := doJSON(t, h, "POST", "/api/v1/rulesets/"+action, payload, map[string]string{"If-Match": s.state.Revision})
		if r.Code != want {
			t.Fatalf("%s: %d %s", action, r.Code, r.Body)
		}
	}
	save := func(tag string) {
		post("save", map[string]any{"tag": tag, "url": "https://rules.example.org/list", "format": "auto", "enabled": true, "updateNow": true}, 200)
	}
	save("ai")
	save("lan_test")
	id := s.state.RuleSets[0].ID
	if s.state.RuleSets[0].DomainCount != 1 || s.state.RuleSets[0].IPCount != 1 || s.state.RuleSets[0].SkippedCount != 1 {
		t.Fatal(s.state.RuleSets)
	}
	read := func(name string) []byte {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(s.mgr.GeoDataDir(), name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	if !bytes.Contains(read(daemon.SiteAsset), []byte("openai.com")) || !bytes.Contains(read(daemon.IPAsset), []byte("LAN_TEST")) {
		t.Fatal("missing tags")
	}
	if r := doJSON(t, h, "POST", "/api/v1/rulesets/update", map[string]string{"id": id}, map[string]string{"If-Match": "stale"}); r.Code != 409 {
		t.Fatal(r.Code)
	}
	rev := s.state.Revision
	inputs["ai"] = "host,chat.example\n1.2.3.4"
	if err := s.changeRuleSet(context.Background(), "update", ruleSetRequest{RuleSet: model.RuleSet{ID: id}}, true); err != nil {
		t.Fatal(err)
	}
	if s.state.Revision != rev || !bytes.Contains(read(daemon.SiteAsset), []byte("chat.example")) || !bytes.Contains(read(daemon.SiteAsset), []byte("example.org")) {
		t.Fatal("background update lost state")
	}
	before := read(daemon.SiteAsset)
	inputs["ai"] = "geoip,CN"
	post("update", map[string]string{"id": id}, 422)
	if !bytes.Equal(before, read(daemon.SiteAsset)) || s.state.RuleSets[0].LastStatus != "error" {
		t.Fatal("failed fetch changed live data")
	}
	if after, _ := os.ReadFile(cfg); !bytes.Equal(cfgBefore, after) {
		t.Fatal("ruleset operation rewrote config")
	}
	st := s.state.Clone()
	st.RuleSets = nil
	r := doJSON(t, h, "POST", "/api/v1/state", map[string]any{"state": st, "apply": false}, nil)
	if r.Code != 200 || len(s.state.RuleSets) != 2 {
		t.Fatalf("metadata lost: %s", r.Body)
	}
	s.state.DNS.RequestRules = append(s.state.DNS.RequestRules, model.DNSRule{Enabled: true, Expr: `qname(ext:"daestudio-site.dat:ai")`})
	post("delete", map[string]string{"id": id}, 422)
	edited := s.state.RuleSets[0]
	edited.Enabled = false
	post("save", edited, 422)
	s.state.DNS.RequestRules = nil
	post("save", edited, 200)
	if bytes.Contains(read(daemon.SiteAsset), []byte("chat.example")) {
		t.Fatal("disabled tag remains")
	}
	edited.Enabled = true
	post("save", edited, 200)
	if !bytes.Contains(read(daemon.SiteAsset), []byte("chat.example")) {
		t.Fatal("re-enable lost last good cache")
	}
	s.state.DNS.RawDSL = `qname(ext:"daestudio-site.dat:ai") -> reject` // stale DSL after switching back to the table
	s.state.DNS.Mode = "visual"
	post("delete", map[string]string{"id": id}, 200)
	if len(s.state.RuleSets) != 1 || bytes.Contains(read(daemon.SiteAsset), []byte("chat.example")) || !bytes.Contains(read(daemon.SiteAsset), []byte("example.org")) {
		t.Fatal("delete failed")
	}
	// Refuse a failed metadata commit, restoring both files.
	site, ip := read(daemon.SiteAsset), read(daemon.IPAsset)
	if e := s.mgr.InstallRuleSets(context.Background(), t.TempDir(), nil, func() error { return errors.New("disk full") }); e == nil || !bytes.Equal(site, read(daemon.SiteAsset)) || !bytes.Equal(ip, read(daemon.IPAsset)) {
		t.Fatal("asset rollback failed")
	}
}
func TestRuleSetAuthorization(t *testing.T) {
	_, h, _, _ := newTestServer(t)
	auth := doJSON(t, h, http.MethodPost, "/api/v1/auth/update", map[string]any{"enabled": true, "username": "admin", "password": "StrongPassword123"}, nil)
	var session struct{ Token string }
	if json.Unmarshal(auth.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("auth setup")
	}
	for _, action := range []string{"", "/save", "/delete", "/update"} {
		method := "POST"
		if action == "" {
			method = "GET"
		}
		if r := doJSON(t, h, method, "/api/v1/rulesets"+action, nil, nil); r.Code != 401 {
			t.Fatalf("%s: %d", action, r.Code)
		}
	}
}
func TestRuleSetProtectedTargets(t *testing.T) {
	for _, raw := range []string{"file:///tmp/rules", "http://127.0.0.2/x", "https://[::1]/", "https://192.0.2.1", "https://user:pw@example.org", "http://169.254.169.254", "http://[64:ff9b:1::1]"} {
		if e := daemon.ValidateRuleSetURL(raw); e == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{"https://example.org/list", "http://example.org:8080/rules"} {
		if e := daemon.ValidateRuleSetURL(raw); e != nil {
			t.Fatal(e)
		}
	}
}

func TestRuleSetRetryAndFailureWrites(t *testing.T) {
	s, h, path, _ := newTestServer(t)
	r := model.RuleSet{ID: "test", Tag: "test", Enabled: true, URL: "https://example.org/list", Format: "auto", AutoUpdateHours: 6}
	s.state.RuleSets = []model.RuleSet{r}
	calls := 0
	message := "offline"
	s.ruleFetch = func(context.Context, model.RuleSet) (ruleset.Result, error) {
		calls++
		if message != "" {
			return ruleset.Result{}, errors.New(message)
		}
		return ruleset.Parse(strings.NewReader("example.org"), "auto")
	}
	now := time.Now()
	s.updateDueRuleSets(now)
	until := s.ruleRetryAfter[r.ID]
	if calls != 1 || until.Before(now.Add(30*time.Minute)) || s.state.RuleSets[0].LastStatus != "error" {
		t.Fatal("first failure did not start cooldown")
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	s.updateDueRuleSets(until.Add(-time.Nanosecond))
	if calls != 1 {
		t.Fatal("retried during cooldown")
	}
	s.updateDueRuleSets(until)
	after, err := os.Stat(path)
	if err != nil || calls != 2 || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("expected retry without rewriting state, calls=%d err=%v", calls, err)
	}
	post := func(action string, want int) {
		t.Helper()
		resp := doJSON(t, h, "POST", "/api/v1/rulesets/"+action, r, map[string]string{"If-Match": s.state.Revision})
		if resp.Code != want {
			t.Fatalf("%s: %d %s", action, resp.Code, resp.Body)
		}
	}
	message = "timeout"
	post("update", 422)
	data, err := os.ReadFile(path)
	if err != nil || calls != 3 || !bytes.Contains(data, []byte("timeout")) {
		t.Fatal("manual retry should persist changed error", err)
	}
	message = ""
	post("update", 200)
	if calls != 4 || len(s.ruleRetryAfter) != 0 {
		t.Fatal("manual success did not clear cooldown")
	}
	message = "offline"
	post("update", 422)
	r.URL += "-new"
	post("save", 200)
	if len(s.ruleRetryAfter) != 0 {
		t.Fatal("new source inherited cooldown")
	}
	post("update", 422)
	post("delete", 200)
	if len(s.ruleRetryAfter) != 0 {
		t.Fatal("deleted rule set retained cooldown")
	}
}
