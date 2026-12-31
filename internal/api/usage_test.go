package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"daed-next/internal/compiler"
)

func TestUsageModeSaveIsExplicitAndPrivate(t *testing.T) {
	t.Setenv("DAESTUDIO_DAE_ADDR", "")
	s, h, statePath, configPath := newTestServer(t)
	// Use real settings with a mock manager so no running service changes.
	s.mockMode = false
	save := func(mode any, apply bool, want int) {
		st := clientState(s.state)
		st.UsageMode = "full"
		res := doJSON(t, h, "POST", "/api/v1/state", map[string]any{"state": st, "usageMode": mode, "apply": apply}, nil)
		if res.Code != want {
			t.Fatalf("save %v returned %d, wanted %d", mode, res.Code, want)
		}
	}
	save(nil, false, 200)
	if s.state.UsageMode != "" {
		t.Fatal("ordinary save enabled traffic monitoring")
	}
	save("../../bad", false, 422)
	save("full", true, 422)
	save("full", false, 200)
	token, err := s.mgr.UsageToken("full", false)
	if err != nil || len(token) != 64 {
		t.Fatal("missing private token", err)
	}
	private := filepath.Join(filepath.Dir(configPath), compiler.UsageInclude("full"))
	stat, err := os.Stat(private)
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("missing private permissions")
	}
	cfg, err := os.ReadFile(configPath)
	if err != nil || !strings.Contains(string(cfg), "include {\n    daestudio-usage-full.dae\n}") {
		t.Fatal("missing private include")
	}
	save(nil, false, 200)
	if s.state.UsageMode != "full" {
		t.Fatal("legacy save lost usage mode")
	}
	snap := doJSON(t, h, "POST", "/api/v1/snapshots", map[string]string{"name": "test"}, nil)
	if snap.Code != 200 {
		t.Fatal("snapshot failed")
	}
	disk, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	boot := doJSON(t, h, "GET", "/api/v1/bootstrap", nil, nil)
	if boot.Code != 200 {
		t.Fatal(boot.Code)
	}
	for _, data := range [][]byte{cfg, disk, snap.Body.Bytes(), boot.Body.Bytes()} {
		if bytes.Contains(data, []byte(token)) {
			t.Fatal("secret sent to browser or captured by snapshot")
		}
	}
	save("relay", false, 200)
	if mode := s.state.UsageMode; mode != "relay" {
		t.Fatal(mode)
	}
	restore := doJSON(t, h, "POST", "/api/v1/snapshots/restore", map[string]any{"id": s.state.Snapshots[0].ID}, nil)
	if restore.Code != 200 || s.state.UsageMode != "relay" {
		t.Fatal("snapshot changed observer mode")
	}
	save("", false, 200)
	if strings.Contains(s.renderConfig(s.state), "daestudio-usage-") {
		t.Fatal("usage still active after disabling")
	}
}

func TestUsagePreviewAndAuth(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	res := doJSON(t, h, "GET", "/api/v1/usage", nil, nil)
	var out usageResponse
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || !out.Mock || out.Mode != "preview" || len(out.Core.Outbounds) != 4 || out.Day.YesterdayAtTime == nil {
		t.Fatal("bad preview")
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("cacheable telemetry")
	}
	s.mu.Lock()
	s.state.Auth.Enabled = true
	s.mu.Unlock()
	if r := doJSON(t, h, "GET", "/api/v1/usage", nil, nil); r.Code != 401 {
		t.Fatalf("unauthenticated access %d", r.Code)
	}
}
func TestUsageExternalReadOnly(t *testing.T) {
	s, _, _, _ := newTestServer(t)
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-only-token" || r.Method != "GET" {
			t.Error("bad API request")
		}
		switch r.URL.Path {
		case "/api/v1/runtime/outbounds":
			io.WriteString(w, `{"counter_since":"2026-12-01T15:34:22+08:00","outbounds":[{"name":"direct","upload_bytes":"120","download_bytes":"18","errors":"0"},{"name":"proxy","upload_bytes":"37","download_bytes":"87","errors":"2"}]}`)
		case "/api/v1/runtime/direct-stats":
			io.WriteString(w, `{"enabled":true,"attached":true,"up_bytes":"90","down_bytes":"10"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer fixture.Close()
	t.Setenv("DAESTUDIO_DAE_ADDR", strings.TrimPrefix(fixture.URL, "http://"))
	t.Setenv("DAESTUDIO_DAE_TOKEN", "test-only-token")
	out := usageResponse{}
	s.readUsageCore(context.Background(), &out)
	if out.Mode != "external" || out.Core == nil || out.Core.DirectStatus != "active" || out.Core.Outbounds[0].Upload != 120 || out.Core.Outbounds[1].Failures != 2 {
		t.Fatalf("incorrect aggregation %v", out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), "test-only-token") {
		t.Fatal("token leaked")
	}
	if s.changeUsageMode("full", false) == nil {
		t.Fatal("external mode overwritten")
	}
	preview := previewUsage(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC))
	if preview.Day.Hours[1].Known || !preview.Day.Hours[0].Known {
		t.Fatal("wrong midnight sample")
	}
}
