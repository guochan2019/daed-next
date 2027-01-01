package daemon

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDailyMeterUnknownZeroAndSplit(t *testing.T) {
	zone := time.FixedZone("UTC+0545", 5*3600+45*60)
	at := time.Date(2026, 12, 31, 15, 59, 30, 0, zone)
	m := NewDailyMeter("")
	m.Observe(at, "wan", 125, 135)
	if s := m.Summary(at); s.Known || s.Hours[15].Known || !s.Partial || s.YesterdayAtTime != nil {
		t.Fatal("first observation incorrectly reported traffic")
	}
	m.Observe(at.Add(time.Minute), "wan", 130, 150)
	m.Observe(at.Add(time.Minute), "wan", 100, 20)
	m.Observe(at, "wan", 0, 0)
	s := m.Summary(at.Add(time.Minute))
	if !s.Known || !s.Partial || s.Hour != 16 || s.Minutes != 960 || s.Hours[15] != (UsageHour{2, 7, true}) || s.Hours[16] != (UsageHour{3, 8, true}) || s.Upload != 5 || s.Download != 15 || s.Hours[17].Known {
		t.Fatalf("invalid hourly split: %#v", s)
	}
	m.Observe(at.Add(3*time.Minute), "wan", 130, 150)
	if s := m.Summary(at.Add(3 * time.Minute)); s.Upload != 5 || s.Download != 15 {
		t.Fatal("out-of-order samples changed the baseline")
	}
	m = NewDailyMeter("")
	m.Observe(at, "wan", 8, 7)
	m.Observe(at.Add(time.Second), "wan", 8, 7)
	if s := m.Summary(at.Add(time.Second)); !s.Known || !s.Hours[15].Known || s.Upload+s.Download != 0 {
		t.Fatal("zero bytes on a monitored link must be a known value")
	}
}

func TestDailyMeterLocalMidnightAndYesterday(t *testing.T) {
	zone := time.FixedZone("UTC+8", 8*3600)
	midnight := time.Date(2026, 12, 31, 0, 0, 0, 0, zone)
	m := NewDailyMeter("")
	// A sample spanning midnight begins a complete day even though the
	// previous evening was observed only partially.
	m.Observe(midnight.Add(-30*time.Second), "wan", 0, 0)
	m.Observe(midnight.Add(30*time.Second), "wan", 60, 120)
	s := m.Summary(midnight.Add(30 * time.Second))
	if s.Partial || s.Date != "2026-12-31" || s.YesterdayAtTime != nil || s.Upload != 30 || s.Download != 60 || s.Hours[23].Known {
		t.Fatalf("bad midnight split: %#v", s)
	}
	// Sample at :30 each minute, including the year change.
	for i := 1; i <= 24*60+10; i++ {
		n := uint64(60 * (i + 1))
		m.Observe(midnight.Add(time.Duration(n-30)*time.Second), "wan", n, 2*n)
	}
	next := midnight.Add(24*time.Hour + 10*time.Minute + 30*time.Second)
	s = m.Summary(next)
	if s.Date != "2027-01-01" || s.Minutes != 10 || !s.Known || s.Partial || s.Upload != 630 || s.Download != 1260 || s.YesterdayAtTime == nil || *s.YesterdayAtTime != 1890 {
		t.Fatalf("bad same-time comparison: %#v", s)
	}
	if stale := m.Summary(next.Add(3 * time.Minute)); !stale.Partial || stale.YesterdayAtTime != nil {
		t.Fatal("stale current data must not be compared to yesterday")
	}
	if unknown := m.Summary(next.Add(24 * time.Hour)); unknown.Known || unknown.YesterdayAtTime != nil {
		t.Fatal("previous day shown as current data")
	}
}

func TestDailyMeterRebase(t *testing.T) {
	at := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	m := NewDailyMeter("")
	m.Observe(at, "a", 1000, 2000)
	m.Observe(at.Add(time.Minute), "a", 1010, 2010)
	m.Observe(at.Add(2*time.Minute), "a", 4, 7)
	m.Observe(at.Add(3*time.Minute), "a", 14, 17)
	m.Observe(at.Add(4*time.Minute), "b", 1000, 1200)
	m.Observe(at.Add(5*time.Minute), "b", 1010, 1220)
	if s := m.Summary(at.Add(5 * time.Minute)); !s.Partial || s.Upload != 30 || s.Download != 40 {
		t.Fatalf("counter reset or interface change added old bytes: %#v", s)
	}
	m.Observe(at.Add(2*time.Hour), "b", 2000, 5000)
	if s := m.Summary(at.Add(2 * time.Hour)); !s.Partial || s.Upload+s.Download != 70 || s.Hours[1].Known {
		t.Fatal("long gap attributed to unobserved hours")
	}
	next := at.Add(76 * time.Hour)
	m.Observe(next, "b", 100000, 400000)
	m.Observe(next.Add(time.Minute), "b", 100003, 400006)
	if s := m.Summary(next.Add(time.Minute)); !s.Partial || s.Upload != 3 || s.Download != 6 || s.YesterdayAtTime != nil {
		t.Fatal("multi-day gap retained stale bytes")
	}
	m.Observe(at, "a", 100, 100)
	if m.Summary(at).Known {
		t.Fatal("backwards clock adjustment retained future samples")
	}
}

func TestDailyMeterRestartAndThrottle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	at := time.Date(2026, 7, 13, 0, 0, 0, 0, time.UTC)
	m := NewDailyMeter(path)
	m.Observe(at, "wan", 5, 10)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected private checkpoint: %v", err)
	}
	m.Observe(at.Add(14*time.Minute), "wan", 19, 38)
	if NewDailyMeter(path).Summary(at.Add(14 * time.Minute)).Known {
		t.Fatal("checkpoint written more often than every 15 min")
	}
	m.Observe(at.Add(15*time.Minute), "wan", 20, 40)
	m = NewDailyMeter(path)
	if s := m.Summary(at.Add(15 * time.Minute)); s.Upload != 15 || s.Download != 30 || s.Partial {
		t.Fatal("periodic checkpoint missing or incomplete")
	}
	m.Observe(at.Add(16*time.Minute), "wan", 21, 42)
	if err := m.Flush(); err != nil {
		t.Fatal(err)
	}
	m = NewDailyMeter(path)
	m.Observe(at.Add(17*time.Minute), "wan", 22, 44)
	if s := m.Summary(at.Add(17 * time.Minute)); s.Upload != 17 || s.Download != 34 || s.Partial {
		t.Fatal("empty or double-counted restart")
	}
	for _, bad := range [][]byte{[]byte("{"), bytes.Repeat([]byte("0"), 100<<10)} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if NewDailyMeter(path).Summary(at).Known {
			t.Fatal("corrupt checkpoint accepted")
		}
	}
}

func TestDailyMeterLargeCountersAndConcurrentReaders(t *testing.T) {
	if got := usageFraction(math.MaxUint64, 30*time.Second, time.Minute); got != math.MaxUint64/2 {
		t.Fatalf("proportional split overflow: %v", got)
	}
	m := NewDailyMeter("")
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 200 {
				m.Summary(at.Add(time.Duration(i) * time.Minute))
			}
		}()
	}
	for i := range 200 {
		m.Observe(at.Add(time.Duration(i)*time.Minute), "wan", uint64(i), uint64(i))
	}
	wg.Wait()
}

func TestDailyMeterYesterdayPrefixAndInterruptedMinute(t *testing.T) {
	base := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	m := NewDailyMeter("")
	// Yesterday was idle until collection stopped part-way through 00:02.
	m.Observe(base, "wan", 84, 111)
	m.Observe(base.Add(150*time.Second), "wan", 84, 111)
	m.Observe(base.Add(24*time.Hour), "wan", 1000, 1000)
	day := base.Add(24 * time.Hour)
	m.Observe(day.Add(120*time.Second), "wan", 1001, 1002)
	s := m.Summary(day.Add(120 * time.Second))
	if s.Partial || s.YesterdayAtTime == nil || *s.YesterdayAtTime != 0 {
		t.Fatal("actual idle interval confused with missing history")
	}
	m.Observe(day.Add(130*time.Second), "wan", 1002, 1003)
	if m.Summary(day.Add(130*time.Second)).YesterdayAtTime != nil {
		t.Fatal("used an incomplete minute to estimate yesterday's amount")
	}
}

func TestDailyMeterClockTransition(t *testing.T) {
	zone, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("time zone database unavailable")
	}
	base := time.Date(2026, time.March, 8, 0, 0, 0, 0, zone)
	m := NewDailyMeter("")
	for i := range 122 {
		m.Observe(base.Add(time.Duration(i)*time.Minute), "wan", uint64(i), uint64(i)*2)
	}
	s := m.Summary(base.Add(121 * time.Minute))
	if s.Hour != 3 || s.Hours[2].Known || !s.Hours[3].Known || s.Upload != 121 || s.Download != 242 || !s.Partial {
		t.Fatal("DST jump changed traffic amounts or invented missing bars")
	}
}
