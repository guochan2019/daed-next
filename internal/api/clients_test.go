package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"daed-next/internal/daemon"
	"daed-next/internal/model"
)

func TestClientsAuth(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	s.mu.Lock()
	s.state.Global.LogLevel = "debug"
	s.mu.Unlock()
	auth := doJSON(t, h, http.MethodPost, "/api/v1/auth/update", map[string]any{"enabled": true, "username": "admin", "password": "StrongPassword123"}, nil)
	var session struct{ Token string }
	if auth.Code != 200 || json.Unmarshal(auth.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("auth setup failed")
	}
	const path = "/api/v1/clients"
	if r := doJSON(t, h, http.MethodGet, path, nil, nil); r.Code != http.StatusUnauthorized {
		t.Fatalf("without token: %d", r.Code)
	}
	r := doJSON(t, h, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + session.Token})
	var data struct {
		OK                       bool
		Clients                  []daemon.ClientDevice
		LogLevel, RouteTelemetry string
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || !data.OK || len(data.Clients) != 4 || data.Clients[0].IP == "" {
		t.Fatalf("unexpected response: %d %s", r.Code, r.Body)
	}
	if data.LogLevel != "debug" || data.RouteTelemetry != "mock" {
		t.Fatalf("wrong telemetry %s", r.Body.String())
	}
	for i, d := range data.Clients {
		if d.Routed != (i < 3) || (len(d.Routes) > 0) != d.Routed || (len(d.RecentConns) > 0) != d.Routed {
			t.Fatalf("missing mock route %+v", d)
		}
	}
	for _, level := range []string{"info", "warn", "error"} {
		s.mu.Lock()
		s.state.Global.LogLevel = level
		s.mu.Unlock()
		r = doJSON(t, h, http.MethodGet, path, nil, map[string]string{"Authorization": "Bearer " + session.Token})
		data.Clients = nil
		if json.Unmarshal(r.Body.Bytes(), &data) != nil || data.LogLevel != level || data.RouteTelemetry != "log_level_too_low" || len(data.Clients) != 4 || len(data.Clients[0].Routes) > 0 || len(data.Clients[0].RecentConns) > 0 {
			t.Fatalf("unexpected low level telemetry %s", r.Body.String())
		}
	}
}

func TestClientMetaUpdates(t *testing.T) {
	s, h, statePath, configPath := newTestServer(t)
	const path = "/api/v1/clients/meta"
	const key = "mac:02:aa:bb:cc:dd:01"
	headers := map[string]string{}
	post := func(body map[string]any, code int) map[string]model.ClientMeta {
		t.Helper()
		r := doJSON(t, h, "POST", path, body, headers)
		if r.Code != code {
			t.Fatalf("status %d, want %d: %s", r.Code, code, r.Body)
		}
		if code != 200 {
			return nil
		}
		var data struct {
			OK         bool
			Revision   string
			ClientMeta map[string]model.ClientMeta
		}
		if err := json.Unmarshal(r.Body.Bytes(), &data); err != nil || !data.OK || data.ClientMeta == nil || data.Revision == "" {
			t.Fatal(r.Body.String())
		}
		headers["If-Match"] = data.Revision
		var disk model.AppState
		b, err := os.ReadFile(statePath)
		if err != nil || json.Unmarshal(b, &disk) != nil || !maps.Equal(disk.ClientMeta, data.ClientMeta) || disk.Revision != data.Revision {
			t.Fatal("state.json differs from response")
		}
		return data.ClientMeta
	}
	auth := doJSON(t, h, "POST", "/api/v1/auth/update", map[string]any{"enabled": true, "username": "admin", "password": "StrongPassword123"}, nil)
	var session struct{ Token string }
	if json.Unmarshal(auth.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatal("auth setup failed")
	}
	post(map[string]any{"restoreAll": true}, 401)
	headers["Authorization"] = "Bearer " + session.Token
	if err := os.WriteFile(configPath, []byte("original config"), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	logs := s.mgr.Logs()
	rev := s.state.Revision
	headers["If-Match"] = rev
	meta := post(map[string]any{"key": "mac:02:AA:BB:CC:DD:01", "hidden": true}, 200)
	if !meta[key].Hidden || headers["If-Match"] == rev {
		t.Fatal("hide failed")
	}
	current := headers["If-Match"]
	headers["If-Match"] = rev
	post(map[string]any{"key": key, "hidden": false}, 409)
	headers["If-Match"] = current
	meta = post(map[string]any{"key": key, "alias": " 客厅\nTV "}, 200)
	if meta[key] != (model.ClientMeta{Hidden: true, Alias: "客厅TV"}) {
		t.Fatal(meta)
	}
	cp := s.state.Clone()
	delete(cp.ClientMeta, key)
	if !s.state.ClientMeta[key].Hidden {
		t.Fatal("clone shares metadata")
	}
	post(map[string]any{"key": "ip:fd00:0::42", "hidden": true}, 200)
	meta = post(map[string]any{"restoreAll": true}, 200)
	if len(meta) != 1 || meta[key] != (model.ClientMeta{Alias: "客厅TV"}) {
		t.Fatal(meta)
	}
	for _, bad := range []string{"mac:01:aa:bb:cc:dd:00", "mac:00:00:00:00:00:00", "mac:02:aa:bb:cc:dd:ee:ff:12", "ip:1.1.1.1", "ip:fd00::1%eth0", "bad"} {
		post(map[string]any{"key": bad, "hidden": true}, 400)
	}
	post(map[string]any{"key": key, "alias": strings.Repeat("猫", 65)}, 400)
	post(map[string]any{"key": key, "alias": strings.Repeat("猫", 64)}, 200)
	meta = post(map[string]any{"key": key, "alias": ""}, 200)
	if len(meta) != 0 {
		t.Fatal(meta)
	}
	after, err := os.Stat(configPath)
	content, readErr := os.ReadFile(configPath)
	if err != nil || readErr != nil || string(content) != "original config" || !os.SameFile(before, after) || before.ModTime() != after.ModTime() || !reflect.DeepEqual(logs, s.mgr.Logs()) {
		t.Fatal("metadata update touched dae configuration or manager logs")
	}
}

func TestNewlyBlockedDevices(t *testing.T) {
	rule := func(expr string, enabled bool) model.RoutingRule {
		return model.RoutingRule{Enabled: enabled, RawExpr: expr, Outbound: "block"}
	}
	prev := model.RoutingConfig{Rules: []model.RoutingRule{rule("sip('192.168.1.4')", true), rule("mac('02:aa:bb:cc:dd:ee')", false)}}
	next := model.RoutingConfig{Rules: []model.RoutingRule{
		rule("sip(192.168.1.4/32)", true), rule("mac('02:AA:BB:CC:DD:EE')", true),
		rule("sip('2409::3')", true), rule("sip('2409::3/128')", true), rule("sip(192.168.1.0/24)", true),
		rule("sip(192.168.1.5,192.168.1.6)", true), rule("sip(192.168.1.7) && dport(443)", true),
		rule("!sip(192.168.1.8)", true), rule("sip(192.168.1.11)", false), rule("mac('ff:ff:ff:ff:ff:ff')", true),
		{Enabled: true, Outbound: "direct", RawExpr: "sip(192.168.1.22)"},
		{Enabled: true, Outbound: "block", Conditions: []model.RoutingCondition{{Field: "sip", Value: "'10.0.0.4'"}}},
	}}
	want := map[string]bool{"mac:02:aa:bb:cc:dd:ee": true, "ip:2409::3": true, "ip:10.0.0.4": true}
	if got := newlyBlockedDevices(prev, next); !maps.Equal(got, want) {
		t.Fatalf("diff %v", got)
	}
	if got := newlyBlockedDevices(next, next); len(got) != 0 {
		t.Fatalf("repeat %v", got)
	}
	next.Mode = "dsl"
	next.RawDSL = "sip('10.0.0.22') -> block\nfallback: direct"
	if got := newlyBlockedDevices(prev, next); !maps.Equal(got, map[string]bool{"ip:10.0.0.22": true}) {
		t.Fatalf("DSL diff %v", got)
	}
}
