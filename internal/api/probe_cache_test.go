package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"daed-next/internal/model"
	"daed-next/internal/prober"
)

func TestBootstrapProbeCacheIsVolatileAndBoundToNode(t *testing.T) {
	s, h, path, _ := newTestServer(t)
	t.Setenv("DAESTUDIO_DAE_API_ADDR", "disabled")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.state.Nodes = []model.Node{{ID: "test", Address: "127.0.0.1", Port: 443, URI: "test://fixture"}}
	s.mu.Unlock()
	response := doJSON(t, h, http.MethodPost, "/api/v1/nodes/probe", map[string]any{"nodeIds": []string{"test"}}, nil)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	get := func() []prober.Result {
		t.Helper()
		var body struct{ ProbeResults []prober.Result }
		rec := doJSON(t, h, http.MethodGet, "/api/v1/bootstrap", nil, nil)
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.ProbeResults
	}
	if results := get(); len(results) != 1 || results[0].ID != "test" || results[0].Error == "请先保存并应用配置，启用入口测速直连规则" {
		t.Fatalf("unexpected bootstrap: %+v", results)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("probe wrote persistent configuration")
	}
	s.mu.Lock()
	s.state.Nodes[0].URI = "test://changed"
	s.mu.Unlock()
	if len(get()) != 0 {
		t.Fatal("stale measurement after node changed")
	}
}
