package api

import (
	"daed-next/internal/daemon"
	"encoding/json"
	"net/http"
	"testing"
)

func TestClientsAuth(t *testing.T) {
	_, h, _, _ := newTestServer(t)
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
		OK      bool
		Clients []daemon.ClientDevice
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil || !data.OK || len(data.Clients) != 4 || data.Clients[0].IP == "" {
		t.Fatalf("unexpected response: %d %s", r.Code, r.Body)
	}
}
