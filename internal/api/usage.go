package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"daed-next/internal/compiler"
	"daed-next/internal/daemon"
)

type usageMonitor struct {
	daily  *daemon.DailyMeter
	boot   string
	source atomic.Value
	coreMu sync.Mutex
	read   *usageRead
	relay  relayHint
}

// Only queries for the same listener, credentials and mode can be joined.
// A completed response is released promptly, even when no page polls again.
type usageKey struct {
	mode, addr  string
	credentials [sha256.Size]byte
}
type usageRead struct {
	key     usageKey
	done    chan struct{}
	core    *daemon.CoreUsage
	failure string
	until   time.Time
}
type relayHint struct {
	key   usageKey
	since string
	until time.Time
}
type usageResponse struct {
	OK        bool              `json:"ok"`
	Mock      bool              `json:"mock"`
	Source    string            `json:"source"`
	Day       daemon.DayUsage   `json:"day"`
	Mode      string            `json:"mode"`
	Core      *daemon.CoreUsage `json:"core,omitempty"`
	CoreError string            `json:"coreError,omitempty"`
}

func (s *Server) initUsage() {
	if s.mockMode || runtime.GOOS != "linux" {
		return
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	s.usage.boot = strings.TrimSpace(string(boot))
	if s.usage.boot == "" {
		s.usage.boot = randomToken()
	}
	s.usage.daily = daemon.NewDailyMeter(filepath.Join(filepath.Dir(s.statePath), "usage-daily.json"))
}

func (s *Server) sampleUsage() {
	iface, up, down, ok := s.mgr.WANBytes()
	if !ok {
		s.usage.source.Store("")
		return
	}
	s.usage.source.Store(iface)
	s.usage.daily.Observe(time.Now(), s.usage.boot+"/"+iface, up, down)
}

// Take a single interface reading each minute, regardless of how many
// browsers are open. Never scan conntrack or call the dae API in this loop.
func (s *Server) RunUsage(ctx context.Context) {
	if s.usage.daily == nil {
		return
	}
	s.sampleUsage()
	timer := time.NewTimer(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			s.sampleUsage()
			if err := s.usage.daily.Flush(); err != nil {
				log.Printf("保存流量统计失败: %v", err)
			}
			return
		case <-timer.C:
			s.sampleUsage()
			timer.Reset(time.Until(time.Now().Truncate(time.Minute).Add(time.Minute)))
		}
	}
}

func (s *Server) changeUsageMode(mode string, apply bool) error {
	if apply {
		return errors.New("统计设置只支持先保存再重启 dae，热重载无法切换监听")
	}
	if mode == "" {
		return nil
	}
	if compiler.UsageInclude(mode) == "" {
		return errors.New("未知出口统计模式")
	}
	if strings.TrimSpace(os.Getenv("DAESTUDIO_DAE_ADDR")) != "" {
		return errors.New("已配置外部 dae 统计接口")
	}
	if s.mockMode {
		return errors.New("预览模式不修改 dae 监听")
	}
	if _, err := s.mgr.UsageToken(mode, true); err != nil {
		return errors.New("无法创建私有统计配置，请检查配置目录权限及同名文件")
	}
	return nil
}

func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	if s.mockMode || runtime.GOOS != "linux" {
		writeJSON(w, 200, previewUsage(now))
		return
	}
	out := usageResponse{OK: true, Day: s.usage.daily.Summary(now)}
	out.Source, _ = s.usage.source.Load().(string)
	s.mu.RLock()
	out.Mode = s.state.UsageMode
	s.mu.RUnlock()
	s.readUsageCore(r.Context(), &out)
	writeJSON(w, 200, out)
}

func (s *Server) readUsageCore(ctx context.Context, out *usageResponse) {
	addr := strings.TrimSpace(os.Getenv("DAESTUDIO_DAE_ADDR"))
	if addr != "" {
		out.Mode = "external"
	}
	if out.Mode == "" {
		return
	}
	var token string
	if addr != "" {
		token = os.Getenv("DAESTUDIO_DAE_TOKEN")
	} else {
		var err error
		addr = daemon.UsageAddress
		token, err = s.mgr.UsageToken(out.Mode, false)
		if err != nil {
			out.CoreError = "缺少有效的私有统计配置，请检查配置文件和权限"
			return
		}
	}
	out.Core, out.CoreError = s.usage.readCounters(ctx, out.Mode, addr, token)
}

func (m *usageMonitor) readCounters(ctx context.Context, mode, addr, token string) (*daemon.CoreUsage, string) {
	key := usageKey{mode, addr, sha256.Sum256([]byte(token))}
	m.coreMu.Lock()
	now := time.Now()
	if r := m.read; r != nil && r.key == key && (r.until.IsZero() || now.Before(r.until)) {
		m.coreMu.Unlock()
		select {
		case <-r.done:
			return r.core, r.failure
		case <-ctx.Done():
			return nil, "已取消出口统计查询"
		}
	}
	r := &usageRead{key: key, done: make(chan struct{})}
	m.read = r
	hint := m.relay
	if mode != "relay" || hint.key != key || !now.Before(hint.until) {
		hint = relayHint{}
	}
	m.coreMu.Unlock()

	// The HTTP transport imposes its own two-second deadline. One departing
	// tab must not cancel a read shared by other authenticated viewers.
	core, err := daemon.ReadCoreUsageForRelay(context.WithoutCancel(ctx), addr, token, hint.since)
	if err != nil {
		r.failure = err.Error()
	} else {
		r.core = &core
	}
	m.coreMu.Lock()
	defer m.coreMu.Unlock()
	close(r.done)
	if m.read != r {
		return r.core, r.failure
	}
	// Never reuse an enabled/unknown observer. Recheck disabled state on
	// epoch change or expiry, without extending the deadline on a hit.
	if mode != "relay" || err != nil || core.DirectStatus != "disabled" {
		m.relay = relayHint{}
	} else if core.Since != hint.since {
		m.relay = relayHint{key, core.Since, now.Add(5 * time.Minute)}
	}
	if err != nil || core.DirectStatus == "unavailable" || core.DirectStatus == "partial" {
		m.read = nil
	} else {
		const window = 2 * time.Second
		r.until = time.Now().Add(window)
		time.AfterFunc(window, func() {
			m.coreMu.Lock()
			if m.read == r {
				m.read = nil
			}
			m.coreMu.Unlock()
		})
	}
	return r.core, r.failure
}

func (m *usageMonitor) resetCounters() {
	m.coreMu.Lock()
	m.read = nil
	m.relay = relayHint{}
	m.coreMu.Unlock()
}

func previewUsage(now time.Time) usageResponse {
	day := daemon.DayUsage{Date: now.Format(time.DateOnly), Hour: now.Hour(), Minutes: now.Hour()*60 + now.Minute(), Known: true, UpdatedAt: now.Format(time.RFC3339)}
	pattern := [24]uint64{490, 190, 145, 70, 95, 80, 175, 370, 285, 540, 690, 455, 730, 520, 650, 340, 480, 780, 890, 725, 980, 750, 520, 490}
	for i := 0; i <= day.Hour; i++ {
		volume := pattern[i] << 20
		if i == day.Hour {
			volume = volume * uint64(now.Minute()*60+now.Second()+1) / 3600
		}
		up := volume * uint64(8+(i*7)%22) / 100
		day.Hours[i] = daemon.UsageHour{Known: true, Upload: up, Download: volume - up}
		day.Upload += up
		day.Download += volume - up
	}
	yesterday := (day.Upload + day.Download) * 88 / 100
	day.YesterdayAtTime = &yesterday
	return usageResponse{OK: true, Mock: true, Mode: "preview", Source: "示例 WAN", Day: day, Core: &daemon.CoreUsage{
		Since: now.AddDate(0, 0, -14).Truncate(time.Hour).Format(time.RFC3339), DirectStatus: "active",
		Outbounds: []daemon.OutboundUsage{
			{Name: "direct", Upload: 75 << 30, Download: 804 << 30},
			{Name: "proxy", Upload: 26 << 30, Download: 490 << 30, Failures: 37},
			{Name: "gaming", Upload: 68 << 30, Download: 312 << 30, Failures: 4},
			{Name: "streaming", Upload: 6 << 30, Download: 102 << 30},
		},
	}}
}
