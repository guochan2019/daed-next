package daemon

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestApplyNativeStats(t *testing.T) {
	body := `{
		"tcp": [
			{"src":"192.168.1.10:41000","upload_bytes":"100","download_bytes":"200","upload_bytes_per_second":"10","download_bytes_per_second":"20"},
			{"src":"192.168.1.10:41001","upload_bytes":"50","download_bytes":"60","upload_bytes_per_second":"5","download_bytes_per_second":"6"},
			{"src":"192.168.1.20:8080","upload_bytes":"7","download_bytes":"8"}
		],
		"udp": [
			{"src":"192.168.1.20:53000","upload_bytes":"3","download_bytes":"4"}
		],
		"truncated": false
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	oldURL := nativeStatsURL
	nativeStatsURL = srv.URL
	defer func() { nativeStatsURL = oldURL }()

	s := clientSample{
		devices: make(clientTable),
		local:   map[netip.Addr]bool{netip.MustParseAddr("192.168.1.99"): true},
	}
	if !applyNativeStats(&s, nil, 0) {
		t.Fatal("applyNativeStats returned false")
	}

	d := s.devices[netip.MustParseAddr("192.168.1.10")]
	if d == nil {
		t.Fatal("missing device .10")
	}
	if d.ActiveConns != 2 || d.TotalUpload != 150 || d.TotalDownload != 260 {
		t.Fatalf("unexpected .10 stats: %+v", d)
	}
	if d.UploadBps != 0 || d.DownloadBps != 0 {
		t.Fatalf("first observation must not report a lifetime burst: %+v", d)
	}

	d = s.devices[netip.MustParseAddr("192.168.1.20")]
	if d == nil || d.ActiveConns != 2 || d.TotalUpload != 10 || d.TotalDownload != 12 {
		t.Fatalf("unexpected .20 stats: %+v", d)
	}
}

func TestNativeSourceIP(t *testing.T) {
	cases := map[string]string{
		"192.168.1.5:443": "192.168.1.5",
		"[fd00::5]:443":   "fd00::5",
		"192.168.1.6":     "192.168.1.6",
	}
	for in, want := range cases {
		got, err := nativeSourceIP(in)
		if err != nil || got.String() != want {
			t.Fatalf("nativeSourceIP(%q) = %v, %v; want %s", in, got, err, want)
		}
	}
}
