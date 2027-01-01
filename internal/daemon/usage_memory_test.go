package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func fullUsageDay(volume uint64) (*DailyMeter, time.Time) {
	m := NewDailyMeter("")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// A complete yesterday and half of today, with no day or sampling gaps.
	var total uint64
	var now time.Time
	for i := 0; i <= 2160; i++ {
		now = start.Add(time.Duration(i) * time.Minute)
		total += volume
		m.Observe(now, "wan", total/5, total-total/5)
	}
	return m, now
}

func BenchmarkDailyMeter(b *testing.B) {
	m, now := fullUsageDay(100_000_000)
	path := filepath.Join(b.TempDir(), "usage-daily.json")
	m.path = path
	if err := m.Flush(); err != nil {
		b.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("Startup", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if !NewDailyMeter(path).Summary(now).Known {
				b.Fatal("missing checkpoint")
			}
		}
		b.ReportMetric(float64(info.Size()), "file-bytes")
	})
	b.Run("Observe", func(b *testing.B) {
		active := NewDailyMeter("")
		var n uint64
		b.ReportAllocs()
		for b.Loop() {
			active.Observe(now, "wan", n, n*4)
			n += 20_000_000
			now = now.Add(time.Minute)
		}
	})
	b.Run("Summary", func(b *testing.B) {
		b.ReportAllocs()
		at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
		for b.Loop() {
			if m.Summary(at).YesterdayAtTime == nil {
				b.Fatal("missing comparison")
			}
		}
	})
	b.Run("Checkpoint", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			m.dirty = true
			if err := m.Flush(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// Compare each elapsed minute against independent cumulative counters.
// Exercise repeated reuse at midnight, including the first minute after
// reloading checkpoints at different points in an hour.
func TestDailyMeterRotatingPages(t *testing.T) {
	base := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	m := NewDailyMeter("")
	var up, down uint64
	var dayBase, priorBase uint64
	var prior, current [1440]uint64
	for minute := 0; minute < 1440*4; minute++ {
		at := base.Add(time.Duration(minute) * time.Minute)
		k := minute % 1440
		if k == 0 {
			prior, current = current, [1440]uint64{}
			priorBase, dayBase = dayBase, up+down
		}
		current[k] = up + down
		m.Observe(at, "wan", up, down)
		if minute%457 == 0 || k == 1439 {
			b, err := json.Marshal(&m.data)
			if err != nil {
				t.Fatal(err)
			}
			m = NewDailyMeter("")
			if !m.data.load(b) {
				t.Fatalf("could not load minute %d", minute)
			}
		}
		s := m.Summary(at)
		if s.Upload+s.Download != up+down-dayBase {
			t.Fatalf("wrong total at minute %d", minute)
		}
		if k > 0 && minute >= 1440 && (s.YesterdayAtTime == nil || *s.YesterdayAtTime != prior[k]-priorBase) {
			t.Fatalf("wrong comparison at minute %d", minute)
		}
		// Vary both the byte width and traffic pattern from hour to hour.
		if minute/60%4 != 1 {
			up += uint64(minute % 256)
			down += uint64(minute+1) << uint(minute%27)
		}
	}
}

func TestDailyMeterLegacyCheckpoint(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 23, 0, 0, time.Local)
	makeDay := func(t time.Time, n int, v uint64) any {
		var hours [24]UsageHour
		var minutes [1440]uint64
		for i := range n {
			hours[i/60].Known = true
			hours[i/60].Download += v
			minutes[i] = v
		}
		return map[string]any{"Date": t.Format(time.DateOnly), "Hours": hours, "Bytes": minutes, "GapAt": 86400}
	}
	path := filepath.Join(t.TempDir(), "usage-daily.json")
	old := map[string]any{"Version": 1, "Source": "wan", "UnixNano": now.UnixNano(), "Download": 743 * 100,
		"Today": makeDay(now, 743, 100), "Yesterday": makeDay(now.AddDate(0, 0, -1), 1440, 70)}
	b, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	m := NewDailyMeter(path)
	for i := 0; i < 46; i++ {
		at := now.Add(time.Duration(i) * time.Minute)
		m.Observe(at, "wan", 0, uint64(743+i)*100)
		s := m.Summary(at)
		if s.Partial || s.Download != uint64(743+i)*100 || s.YesterdayAtTime == nil || *s.YesterdayAtTime != uint64(743+i)*70 {
			t.Fatalf("migration lost history at %d", i)
		}
		if i == 24 {
			m = NewDailyMeter(path)
		}
	}
}

func TestDailyMeterPackedBoundaries(t *testing.T) {
	var minutes [60]uint64
	if packMinutes(minutes[:]) != nil {
		t.Fatal("empty hour allocated storage")
	}
	minutes[0] = ^uint64(0)
	page := packMinutes(minutes[:])
	if total, ok := minutePrefix(page, 60); !ok || total != minutes[0] {
		t.Fatal(total)
	}
	d := usageCheckpointData{UnixNano: 1, Version: 2}
	for _, bad := range [][]byte{page[:len(page)-1], append(page, 0), {128}} {
		d.Pages[0] = bad
		b, _ := json.Marshal(d)
		var restored usageCheckpointData
		if restored.load(b) {
			t.Fatal("invalid page accepted")
		}
	}
}
