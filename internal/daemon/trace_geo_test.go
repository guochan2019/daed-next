package daemon

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTraceGeoLocalLists(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{mockMode: true, previewAssetDir: dir}
	// One GeoIP CIDR (10.0.0.0/8) and one GeoSite suffix (example.test).
	for name, body := range map[string][]byte{
		"geoip.dat":   {10, 14, 10, 2, 'X', 'Y', 18, 8, 10, 4, 10, 0, 0, 0, 16, 8},
		"geosite.dat": append([]byte{10, 22, 10, 2, 'X', 'Y', 18, 16, 8, 2, 18, 12}, []byte("example.test")...),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lookup, closeFiles := m.OpenTraceGeo(context.Background(), "domain(geosite:xy) && dip(geoip:xy)")
	defer closeFiles()
	for _, tc := range []struct {
		k, code, value string
		hit, known     bool
	}{
		{"geoip", "xy", "10.5.0.2", true, true}, {"geoip", "XY", "192.168.1.1", false, true},
		{"geosite", "xy", "docs.example.test", true, true}, {"geosite", "xy", "badexample.test", false, true},
		{"geosite", "xx", "docs.example.test", false, false}, {"geosite", "xy@cn", "docs.example.test", false, false},
	} {
		if hit, known := lookup(tc.k, tc.code, tc.value); hit != tc.hit || known != tc.known {
			t.Errorf("%+v: %v %v", tc, hit, known)
		}
	}
	if _, ok := geoContains(context.Background(), bufio.NewReader(bytes.NewReader([]byte{18, 255})), true, "example.test"); ok {
		t.Error("truncated data accepted")
	}
}
