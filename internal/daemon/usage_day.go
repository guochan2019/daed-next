package daemon

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"log"
	"math/bits"
	"os"
	"sync"
	"time"
)

type UsageHour struct {
	Upload   uint64 `json:"upload"`
	Download uint64 `json:"download"`
	Known    bool   `json:"known"`
}

type DayUsage struct {
	Date            string        `json:"date"`
	Hour            int           `json:"hour"`
	Minutes         int           `json:"minutes"`
	Upload          uint64        `json:"upload"`
	Download        uint64        `json:"download"`
	Hours           [24]UsageHour `json:"hours"`
	YesterdayAtTime *uint64       `json:"yesterdayAtTime"`
	Partial         bool          `json:"partial"`
	Known           bool          `json:"known"`
	UpdatedAt       string        `json:"updatedAt,omitempty"`
}

const (
	usageCheckpoint = 15 * time.Minute
	// Bridge a normal restart since the last checkpoint, but don't spread
	// hours of unobserved traffic over fabricated hourly bars.
	usageMaxGap    = 20 * time.Minute
	fullDaySeconds = 24 * 60 * 60
)

// Each wall-clock hour needs only one sealed page. Until that hour ends
// today it contains yesterday's minute counters for the comparison. Then
// today's counters can replace it, since we never query an earlier hour.
// Only the hour currently being sampled is stored as uncompressed uint64s.
type usageCheckpointData struct {
	Version          int
	Source           string
	UnixNano         int64
	Upload, Download uint64
	Date             int
	Hour             int
	GapAt            int // first missing second of the day, or fullDaySeconds
	Hours            [24]UsageHour
	Current          [60]uint64
	Pages            [24][]byte
	YesterdayGap     int
	YesterdayBase    [24]uint64 // cumulative bytes before each hour
}

func usageDate(t time.Time) int {
	y, month, d := t.Date()
	return y*10000 + int(month)*100 + d
}

// Zero-traffic hours need no page. Uvarints preserve exact bytes at any
// link speed. Even a full day of maximal counters takes at most 14,400 bytes.
func packMinutes(minutes []uint64) []byte {
	var tmp [60 * binary.MaxVarintLen64]byte
	data := tmp[:0]
	var nonzero uint64
	for _, n := range minutes {
		nonzero |= n
		data = binary.AppendUvarint(data, n)
	}
	if nonzero == 0 {
		return nil
	}
	return append([]byte(nil), data...)
}

// Empty pages represent zero counts. Coverage is tracked separately by
// the two gap boundaries, so a missing sample never looks like an idle link.
func minutePrefix(data []byte, elapsed int) (uint64, bool) {
	if len(data) == 0 {
		return 0, true
	}
	var sum uint64
	for elapsed > 0 {
		value, n := binary.Uvarint(data)
		if n <= 0 {
			return 0, false
		}
		if elapsed < 60 {
			return sum + usageFraction(value, time.Duration(elapsed), 60), true
		}
		sum += value
		data = data[n:]
		elapsed -= 60
	}
	return sum, true
}

// DailyMeter accepts cumulative counters, never rates. Changes of source
// (for example a different interface or boot ID) start a fresh baseline.
type DailyMeter struct {
	mu        sync.Mutex
	path      string
	lastWrite time.Time
	dirty     bool
	data      usageCheckpointData
}

func NewDailyMeter(path string) *DailyMeter {
	m := &DailyMeter{path: path}
	if path == "" {
		return m
	}
	f, err := os.Open(path)
	if err != nil {
		return m
	}
	defer f.Close()
	// The checkpoint is local but may have been truncated or hand-edited.
	// Allocate only the on-disk size, with a hard cap even for legacy files.
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 80<<10 {
		return m
	}
	b := make([]byte, int(info.Size()))
	if _, err = io.ReadFull(f, b); err != nil || !m.data.load(b) {
		m.data = usageCheckpointData{}
		return m
	}
	m.lastWrite = time.Unix(0, m.data.UnixNano)
	return m
}

func (d *usageCheckpointData) load(b []byte) bool {
	if json.Unmarshal(b, d) != nil || d.UnixNano <= 0 || len(d.Source) > 512 {
		return false
	}
	if d.Version == 1 {
		return d.migrate(b)
	}
	if d.Version != 2 || d.Hour < 0 || d.Hour >= 24 || d.GapAt < 0 || d.GapAt > fullDaySeconds || d.YesterdayGap < 0 || d.YesterdayGap > fullDaySeconds {
		return false
	}
	for _, page := range d.Pages {
		if len(page) == 0 {
			continue
		}
		if len(page) > 60*binary.MaxVarintLen64 {
			return false
		}
		for range 60 {
			_, n := binary.Uvarint(page)
			if n <= 0 {
				return false
			}
			page = page[n:]
		}
		if len(page) != 0 {
			return false
		}
	}
	return true
}

// Import the development build's two-day JSON without keeping that larger
// representation after startup. The main panel state is unaffected.
func (d *usageCheckpointData) migrate(b []byte) bool {
	type legacyDay struct {
		Date  string
		Hours [24]UsageHour
		Bytes [1440]uint64
		GapAt int
	}
	var old struct{ Today, Yesterday legacyDay }
	at := time.Unix(0, d.UnixNano)
	if json.Unmarshal(b, &old) != nil || old.Today.Date != at.Format(time.DateOnly) {
		return false
	}
	d.Version = 2
	d.Date = usageDate(at)
	d.Hour = at.Hour()
	d.GapAt = old.Today.GapAt
	d.Hours = old.Today.Hours
	if old.Yesterday.Date == at.AddDate(0, 0, -1).Format(time.DateOnly) {
		d.recordYesterday(old.Yesterday.GapAt, &old.Yesterday.Hours)
	}
	for hour := range d.Pages {
		start := hour * 60
		if hour < d.Hour && hour*3600 < d.GapAt {
			d.Pages[hour] = packMinutes(old.Today.Bytes[start : start+60])
		} else if hour >= d.Hour && hour*3600 < d.YesterdayGap {
			d.Pages[hour] = packMinutes(old.Yesterday.Bytes[start : start+60])
		}
	}
	copy(d.Current[:], old.Today.Bytes[d.Hour*60:][:60])
	return true
}

func usageSecond(t time.Time) int {
	return (t.Hour()*60+t.Minute())*60 + t.Second()
}

func (d *usageCheckpointData) recordYesterday(gap int, hours *[24]UsageHour) {
	d.YesterdayGap = gap
	var total uint64
	for i, h := range hours {
		d.YesterdayBase[i] = total
		total += h.Upload + h.Download
		if i*3600 >= gap {
			d.Pages[i] = nil
		}
	}
}

func (d *usageCheckpointData) rotate(t time.Time) {
	date, hour := usageDate(t), t.Hour()
	if d.Date == date && d.Hour == hour {
		return
	}
	if d.Hour*3600 < d.GapAt {
		d.Pages[d.Hour] = packMinutes(d.Current[:])
	} else {
		d.Pages[d.Hour] = nil
	}
	d.Current = [60]uint64{}
	d.Hour = hour
	if d.Date == date {
		return
	}
	if d.Date == usageDate(t.AddDate(0, 0, -1)) {
		d.recordYesterday(d.GapAt, &d.Hours)
	} else {
		d.Pages = [24][]byte{}
		d.YesterdayGap = 0
		d.YesterdayBase = [24]uint64{}
	}
	d.Date = date
	d.Hours = [24]UsageHour{}
	d.GapAt = 0
	if usageSecond(t) == 0 {
		d.GapAt = fullDaySeconds
	}
}

// A cumulative fraction avoids dropping remainder bytes at each boundary
// and keeps multiplication exact even on large links.
func usageFraction(bytes uint64, elapsed, total time.Duration) uint64 {
	if elapsed == total {
		return bytes
	}
	hi, lo := bits.Mul64(bytes, uint64(elapsed))
	n, _ := bits.Div64(hi, lo, uint64(total))
	return n
}

func (d *usageCheckpointData) distribute(start, end time.Time, up, down uint64) {
	span := end.Sub(start)
	var sent, received uint64
	for at := start; at.Before(end); {
		d.rotate(at)
		next := at.Truncate(time.Minute).Add(time.Minute)
		if next.After(end) {
			next = end
		}
		tx := usageFraction(up, next.Sub(start), span)
		rx := usageFraction(down, next.Sub(start), span)
		h := &d.Hours[at.Hour()]
		h.Known = true
		h.Upload += tx - sent
		h.Download += rx - received
		d.Current[at.Minute()] += (tx - sent) + (rx - received)
		sent, received = tx, rx
		at = next
	}
}

func (m *DailyMeter) Observe(now time.Time, source string, upload, download uint64) {
	if source == "" || len(source) > 512 || now.UnixNano() <= 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := &m.data
	if d.UnixNano > 0 {
		prev := time.Unix(0, d.UnixNano).In(now.Location())
		span := now.Sub(prev)
		if span <= 0 {
			// Ignore duplicate or out-of-order samples. A large backward
			// jump (e.g. time sync after boot) invalidates the time axis.
			if span >= -usageMaxGap {
				return
			}
			*d = usageCheckpointData{}
		} else if span <= usageMaxGap && d.Source == source && upload >= d.Upload && download >= d.Download && d.Date == usageDate(prev) {
			d.distribute(prev, now, upload-d.Upload, download-d.Download)
			_, before := prev.Zone()
			_, after := now.Zone()
			if before != after {
				// A repeated or skipped hour cannot be compared by wall time.
				d.GapAt = 0
			}
		} else {
			d.GapAt = min(d.GapAt, usageSecond(prev))
		}
	}
	d.rotate(now)
	d.Version, d.Source, d.UnixNano = 2, source, now.UnixNano()
	d.Upload, d.Download = upload, download
	m.dirty = true
	if m.path != "" && (m.lastWrite.IsZero() || now.Before(m.lastWrite) || now.Sub(m.lastWrite) >= usageCheckpoint) {
		m.lastWrite = now
		if err := m.flushLocked(); err != nil {
			log.Printf("保存流量统计失败: %v", err)
		}
	}
}

func (m *DailyMeter) Summary(now time.Time) DayUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := DayUsage{Date: now.Format(time.DateOnly), Hour: now.Hour(), Minutes: now.Hour()*60 + now.Minute(), Partial: true}
	d := &m.data
	if d.Date != usageDate(now) || d.UnixNano > now.UnixNano() {
		return out
	}
	at := time.Unix(0, d.UnixNano).In(now.Location())
	out.UpdatedAt = at.Format(time.RFC3339)
	out.Hours = d.Hours
	for _, h := range out.Hours {
		out.Upload += h.Upload
		out.Download += h.Download
		out.Known = out.Known || h.Known
	}
	out.Partial = !out.Known || d.GapAt < fullDaySeconds || now.Sub(at) > 2*time.Minute
	// Align comparison with the last observation, not the browser clock.
	// Interpolate only the current minute from yesterday's completed bucket.
	second := usageSecond(at)
	// If yesterday's first gap was part-way into this minute, we do
	// not have the complete bucket required for interpolation.
	required := (second + 59) / 60 * 60
	if out.Partial || d.YesterdayGap == 0 || d.YesterdayGap < required || at.Hour() != d.Hour {
		return out
	}
	within, ok := minutePrefix(d.Pages[d.Hour], second%3600)
	if !ok {
		return out
	}
	then := d.YesterdayBase[d.Hour] + within
	out.YesterdayAtTime = &then
	return out
}

// Flush persists any pending samples on clean shutdown. An empty path
// gives an in-memory meter, used for previews.
func (m *DailyMeter) Flush() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.flushLocked()
}

func (m *DailyMeter) flushLocked() error {
	if !m.dirty || m.path == "" {
		return nil
	}
	if err := WritePrivateStream(m.path, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(&m.data)
	}); err != nil {
		return err
	}
	m.dirty = false
	return nil
}
