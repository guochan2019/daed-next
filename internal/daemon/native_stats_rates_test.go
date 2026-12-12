package daemon

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestApplyNativeStatsRates(t *testing.T) {
	body := `{"tcp":[{"id":"flow-test","src":"192.168.1.10:41000","dst":"example.com:443","upload_bytes":"150","download_bytes":"260"}],"udp":[]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	oldURL := nativeStatsURL
	nativeStatsURL = srv.URL
	defer func() { nativeStatsURL = oldURL }()

	s := clientSample{devices: make(clientTable), local: map[netip.Addr]bool{}}
	prev := map[string]flowBytes{"flow-test": {tx: 100, rx: 200}}
	if !applyNativeStats(&s, prev, 2) {
		t.Fatal("applyNativeStats returned false")
	}
	d := s.devices[netip.MustParseAddr("192.168.1.10")]
	if d == nil || d.TotalUpload != 50 || d.TotalDownload != 60 {
		t.Fatalf("unexpected delta totals: %+v", d)
	}
	if d.UploadBps != 25 || d.DownloadBps != 30 {
		t.Fatalf("unexpected derived rates: %+v", d)
	}
}
