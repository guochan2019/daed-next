package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWANRouteSelection(t *testing.T) {
	const ipv4 = `Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
split 00000000 00000000 0001 0 0 0 00000080 0 0 0
reject 00000000 00000000 0201 0 0 1 00000000 0 0 0
down 00000000 00000000 0000 0 0 2 00000000 0 0 0
backup 00000000 00000000 0003 0 0 90 00000000 0 0 0
wan.3 00000000 00000000 0003 0 0 10 00000000 0 0 0
wan.4 00000000 00000000 0003 0 0 10 00000000 0 0 0
`
	if got := scanDefaultRoute(strings.NewReader(ipv4), false); got != "wan.3" {
		t.Fatal(got)
	}
	const zero = "00000000000000000000000000000000"
	row := func(prefix, source, metric, flags, name string) string {
		return fmt.Sprintf("%s %s %s %s %s %s 00000001 00000000 %s %s\n", zero, prefix, zero, source, zero, metric, flags, name)
	}
	ipv6 := row("00", "00", "00000000", "00200201", "lo") +
		row("20", "00", "00000001", "00000001", "local") +
		row("00", "20", "00000002", "00000001", "specific") +
		row("00", "00", "00000010", "00000003", "backup") +
		row("00", "00", "0000000a", "00000003", "wan6")
	if got := scanDefaultRoute(strings.NewReader(ipv6), true); got != "wan6" {
		t.Fatal(got)
	}
	if got := scanDefaultRoute(strings.NewReader("broken\n"+strings.Repeat("x", 2048)+ipv4), false); got != "" {
		t.Fatal(got)
	}
}

func TestWANRateBurstUsesCacheUntilSourceChanges(t *testing.T) {
	m := &Manager{wanIface: "wan", lastNetSample: time.Now(), lastUpBps: 12, lastDownBps: 34}
	m.SetUsageWAN("wan ")
	if up, down := m.sampleBandwidthUnlocked(); up != 12 || down != 34 {
		t.Fatal(up, down)
	}
	m.SetUsageWAN("wan2")
	if !m.lastNetSample.IsZero() {
		t.Fatal("old interface rate still cached")
	}
}

// Benchmark the same two procfs reads against repeatable fixtures, with the
// default route and its device last. Includes file open and close overhead.
func BenchmarkWANSample(b *testing.B) {
	for _, size := range []int{8, 256} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			var route, dev strings.Builder
			route.WriteString("Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n")
			for i := 0; i < size; i++ {
				fmt.Fprintf(&route, "eth%d\t%08X\t00000000\t0001\t0\t0\t0\t00FFFFFF\t0\t0\t0\n", i, i+1)
				fmt.Fprintf(&dev, " eth%d: 1000 2 0 0 0 0 0 0 2010 4 0 0 0 0 0 0\n", i)
			}
			route.WriteString("wan\t00000000\t0100000A\t0003\t0\t0\t10\t00000000\t0\t0\t0\n")
			dev.WriteString(" wan: 123456789 2 0 0 0 0 0 0 987654321 4 0 0 0 0 0 0\n")
			dir := b.TempDir()
			rp, dp := filepath.Join(dir, "route"), filepath.Join(dir, "dev")
			if err := os.WriteFile(rp, []byte(route.String()), 0600); err != nil {
				b.Fatal(err)
			}
			if err := os.WriteFile(dp, []byte(dev.String()), 0600); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				name := readDefaultRoute(rp, false)
				_, rx, tx, ok := readWANCounters(dp, name)
				if !ok || rx != 123456789 || tx != 987654321 {
					b.Fatal(name, rx, tx)
				}
			}
		})
	}
}
