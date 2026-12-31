package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"daed-next/internal/model"
)

func TestLargeSnapshotRestartSaveRestore(t *testing.T) {
	s, h, path, _ := newTestServer(t)
	original := s.state.Clone()
	note := strings.Repeat("large snapshot value & 订阅", 2000)
	original.Groups[0].Description = note
	s.state = original
	create := doJSON(t, h, "POST", "/api/v1/snapshots", map[string]string{"name": "large"}, nil)
	if create.Code != 200 || bytes.Contains(create.Body.Bytes(), []byte("configDae")) || bytes.Contains(create.Body.Bytes(), []byte("stateJson")) {
		t.Fatalf("snapshot list status %d / %d bytes", create.Code, create.Body.Len())
	}
	id := s.state.Snapshots[0].ID
	if s.state.Snapshots[0].StateJSON != "" {
		t.Fatal("payload left uncompressed")
	}
	st := clientState(s.state)
	st.Groups[0].Description = "replacement"
	// Even a stale client that omits the list must not drop the stored backups.
	st.Snapshots = nil
	saved := doJSON(t, h, "POST", "/api/v1/state", map[string]any{"state": st}, nil)
	if saved.Code != 200 || len(s.state.Snapshots) == 0 || bytes.Contains(saved.Body.Bytes(), []byte("large snapshot value")) {
		t.Fatalf("save status %d / %d bytes", saved.Code, saved.Body.Len())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk model.AppState
	if err = json.Unmarshal(raw, &disk); err != nil || len(disk.Snapshots) == 0 || disk.Snapshots[0].ConfigDAE == "" || disk.Snapshots[0].StateJSON == "" {
		t.Fatalf("legacy disk format lost: %v", err)
	}
	// Exercise the pre-upgrade indented state format including unknown fields.
	formatted, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	formatted = append(formatted[:len(formatted)-1], []byte(`,"future":{"version":3}}`)...)
	if err = os.WriteFile(path, formatted, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.loadOrInitState(); err != nil {
		t.Fatal(err)
	}
	boot := doJSON(t, h, "GET", "/api/v1/bootstrap", nil, nil)
	if boot.Code != 200 || bytes.Contains(boot.Body.Bytes(), []byte("large snapshot value")) {
		t.Fatal("bootstrap returned snapshot secrets")
	}
	restore := doJSON(t, h, "POST", "/api/v1/snapshots/restore", map[string]string{"id": id}, nil)
	if restore.Code != 200 || s.state.Groups[0].Description != note || s.state.Snapshots[0].ID != id {
		t.Fatalf("restore status %d", restore.Code)
	}
}

func TestStateFileCompatibility(t *testing.T) {
	st := model.DefaultState()
	st.ClientMeta = map[string]model.ClientMeta{"ip:192.168.1.12": {Alias: "电脑"}}
	for i := 0; i < 20; i++ {
		st.Snapshots = append(st.Snapshots, model.Snapshot{ID: fmt.Sprint(i), ConfigDAE: strings.Repeat(fmt.Sprintf("row #%d\n", i), 6500)})
	}
	dir := t.TempDir()
	before, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var decoded model.AppState
	if err = readPanelState(bytes.NewReader(before), &decoded); err != nil {
		t.Fatal(err)
	}
	if err = writePanelState(dir+"/state.json", decoded); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dir + "/state.json")
	if err != nil {
		t.Fatal(err)
	}
	var restored model.AppState
	if err = json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(restored)
	if !bytes.Equal(before, after) || bytes.Count(raw, []byte(`"snapshots":`)) != 1 {
		t.Fatal("round trip changed configuration")
	}
	info, _ := os.Stat(dir + "/state.json")
	if info.Mode().Perm() != 0600 {
		t.Fatal("private state file permissions changed")
	}
	for _, bad := range []string{`{"version":"1","snapshots":{}}`, `{"version":"1","snapshots":[{}`, `{"version":"1"}[]`} {
		if err = readPanelState(strings.NewReader(bad), &restored); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestEndpointRevisionCache(t *testing.T) {
	s, _, _, _ := newTestServer(t)
	s.syncTrackedEndpoints()
	if s.endpointRevision != s.state.Revision {
		t.Fatal("missing revision")
	}
	first := s.endpointRefresh
	s.syncTrackedEndpoints()
	if s.endpointRefresh != first {
		t.Fatal("identical revision reprocessed")
	}
	s.state.Revision = "next"
	s.syncTrackedEndpoints()
	if s.endpointRevision != "next" {
		t.Fatal("skipped new revision")
	}
	s.endpointRefresh = time.Now().Add(-time.Second)
	s.syncTrackedEndpoints()
	if !s.endpointRefresh.After(time.Now()) {
		t.Fatal("refresh timer did not run")
	}
}

func TestProtectedSnapshotList(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	s.state.Snapshots = []model.Snapshot{{ID: "keep", ConfigDAE: "old content"}}
	st := clientState(s.state)
	st.Snapshots = []model.Snapshot{{ID: "keep", ConfigDAE: "new content", StateJSON: "injected"}}
	res := doJSON(t, h, http.MethodPost, "/api/v1/state", map[string]any{"state": st}, nil)
	if res.Code != 200 || len(s.state.Snapshots) != 1 || s.state.Snapshots[0].ConfigDAE != "old content" || s.state.Snapshots[0].StateJSON != "" {
		t.Error("normal save overwrote snapshot")
	}
}
