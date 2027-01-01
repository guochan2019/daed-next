package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWANCounterDoesNotDoubleCount(t *testing.T) {
	dev := " br-lan: 124 0 0 0 0 0 0 0 590 0\n eth0: 900 0 0 0 0 0 0 0 223 0\n pppoe-wan: 590 0 0 0 0 0 0 0 124 0\n"
	iface, rx, tx, ok := scanWANCounters(strings.NewReader(dev), "pppoe-wan")
	if !ok || iface != "pppoe-wan" || rx != 590 || tx != 124 {
		t.Fatal(iface, rx, tx, ok)
	}
	for _, data := range []string{dev, "wan: 1 2", "wan: 34 0 0 0 0 0 0 0 -1 0", "wan: bad 0 0 0 0 0 0 0 32 0"} {
		if _, _, _, ok := scanWANCounters(strings.NewReader(data), "wan"); ok {
			t.Fatal("unexpected WAN reading")
		}
	}
}

func TestUsageIncludeRejectsForeignFile(t *testing.T) {
	dir := t.TempDir()
	m := NewManager("", filepath.Join(dir, "config.dae"), true)
	path := filepath.Join(dir, "daestudio-usage-full.dae")
	if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UsageToken("full", true); err == nil {
		t.Fatal("unexpected overwrite")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "existing" {
		t.Fatal("overwritten")
	}
	if err := os.Symlink(path, filepath.Join(dir, "daestudio-usage-relay.dae")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UsageToken("relay", true); err == nil {
		t.Fatal("followed symlink")
	}
}
