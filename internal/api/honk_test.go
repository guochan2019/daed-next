package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHonkSummaryContract(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer local-only" {
			t.Errorf("unexpected credentials or method")
		}
		switch r.URL.RequestURI() {
		case "/api/v1/version":
			fmt.Fprint(w, `{"api":{"name":"daeuniverse/native","major":1},"engine":{"name":"honk","version":"dev"}}`)
		case "/api/v1/runtime?detail=summary":
			fmt.Fprint(w, `{"lifecycle":{"state":"running"},"process":{"cpu_percent":4.5},"traffic":{"connections":{"total":11},"rates":{"upload_bytes_per_second":"52","download_bytes_per_second":null}}}`)
		case "/api/v1/runtime/memory":
			w.WriteHeader(404)
		case "/api/v1/dns/cache?limit=1":
			fmt.Fprint(w, `{"entries":[{"name":"private.example"}],"usage":{"entries":"10","entry_capacity":"99"}}`)
		case "/api/v1/groups":
			fmt.Fprint(w, `[{"name":"Proxy","policy":{"kind":"score","native":"hidden"},"member_count":12,"selection":{"tcp_member_id":"secret"}}]`)
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer upstream.Close()
	s, e := readHonk(context.Background(), upstream.Listener.Addr().String(), "local-only")
	if e != nil || s.Version != "dev" || len(s.Missing) != 1 || len(s.Groups) != 1 || s.Groups[0].Policy.Kind != "score" || s.CacheSize == nil || s.CacheSize.String() != "10" || s.Runtime.Traffic.Rates.Up == nil || s.Runtime.Traffic.Rates.Up.String() != "52" {
		t.Fatalf("result %+v err %v", s, e)
	}
	data, _ := json.Marshal(s)
	for _, s := range []string{"private.example", "secret", "hidden", "local-only"} {
		if strings.Contains(string(data), s) {
			t.Errorf("unexpected field: %s", s)
		}
	}
}

func TestHonkNeverFollowsRedirectsOrConnectsOffHost(t *testing.T) {
	for _, addr := range []string{"example.test:80", "192.168.0.1:8080", "http://127.0.0.1:80", "127.0.0.1:0"} {
		if _, err := readHonk(context.Background(), addr, ""); err == nil {
			t.Errorf("accepted %q", addr)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/version" {
			t.Errorf("redirect followed")
		}
		http.Redirect(w, r, "/other", 302)
	}))
	defer upstream.Close()
	if _, err := readHonk(context.Background(), upstream.Listener.Addr().String(), ""); err == nil {
		t.Error("accepted redirect")
	}
}
