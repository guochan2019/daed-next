package daemon

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestOutboundTrafficTracksGroupRatesAndResets(t *testing.T) {
	body := `{"counter_since":"c1","outbounds":[{"name":"tokyo","kind":"group","active_connections":1,"upload_bytes":"100","download_bytes":"200"},{"name":"direct","kind":"builtin","active_connections":9,"upload_bytes":"999","download_bytes":"999"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()
	oldURL := nativeOutboundsURL
	nativeOutboundsURL = srv.URL
	defer func() { nativeOutboundsURL = oldURL }()

	tracker := newOutboundTrafficTracker()
	now := time.Unix(1000, 0)
	tracker.now = func() time.Time { return now }

	first := tracker.Sample(true, false)
	if len(first) != 1 {
		t.Fatalf("expected only group outbounds, got %#v", first)
	}
	tokyo := first["tokyo"]
	if tokyo.UploadBps != 0 || tokyo.DownloadBps != 0 || tokyo.TotalUpload != 100 || tokyo.TotalDownload != 200 || tokyo.ActiveConns != 1 {
		t.Fatalf("unexpected first sample: %#v", tokyo)
	}

	now = now.Add(2 * time.Second)
	body = `{"counter_since":"c1","outbounds":[{"name":"tokyo","kind":"group","active_connections":2,"upload_bytes":"300","download_bytes":"500"}]}`
	second := tracker.Sample(true, false)
	tokyo = second["tokyo"]
	if tokyo.UploadBps != 100 || tokyo.DownloadBps != 150 || tokyo.TotalUpload != 300 || tokyo.TotalDownload != 500 || tokyo.ActiveConns != 2 {
		t.Fatalf("unexpected second sample: %#v", tokyo)
	}

	now = now.Add(2 * time.Second)
	body = `{"counter_since":"c2","outbounds":[{"name":"tokyo","kind":"group","active_connections":1,"upload_bytes":"10","download_bytes":"20"}]}`
	reset := tracker.Sample(true, false)
	tokyo = reset["tokyo"]
	if tokyo.UploadBps != 0 || tokyo.DownloadBps != 0 || tokyo.TotalUpload != 10 || tokyo.TotalDownload != 20 {
		t.Fatalf("unexpected reset sample: %#v", tokyo)
	}
}

func TestOutboundTrafficIgnoresHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()
	oldURL := nativeOutboundsURL
	nativeOutboundsURL = srv.URL
	defer func() { nativeOutboundsURL = oldURL }()

	tracker := newOutboundTrafficTracker()
	got := tracker.Sample(true, false)
	if len(got) != 0 {
		t.Fatalf("expected empty traffic on HTTP failure, got %#v", got)
	}
}
