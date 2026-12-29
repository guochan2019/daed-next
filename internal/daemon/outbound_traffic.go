package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// nativeOutboundsURL is the dae native API's per-outbound counter endpoint.
// It is a variable so tests can point it at an httptest server.
var nativeOutboundsURL = "http://127.0.0.1:9527/api/v1/runtime/outbounds"

type nativeOutbound struct {
	Name              string  `json:"name"`
	Kind              string  `json:"kind"`
	ActiveConnections int     `json:"active_connections"`
	UploadBytes       *string `json:"upload_bytes"`
	DownloadBytes     *string `json:"download_bytes"`
}

type nativeOutboundsResponse struct {
	CounterSince string           `json:"counter_since"`
	Outbounds    []nativeOutbound `json:"outbounds"`
}

// OutboundTraffic reports live throughput and cumulative byte counters for a
// policy group, sourced from dae's native runtime/outbounds endpoint.
type OutboundTraffic struct {
	UploadBps     int64 `json:"uploadBps"`
	DownloadBps   int64 `json:"downloadBps"`
	TotalUpload   int64 `json:"totalUpload"`
	TotalDownload int64 `json:"totalDownload"`
	ActiveConns   int   `json:"activeConns"`
}

type outboundCounters struct {
	upload   uint64
	download uint64
}

type outboundTrafficTracker struct {
	mu         sync.Mutex
	lastSample time.Time
	lastSince  string
	prev       map[string]outboundCounters
	snapshot   map[string]OutboundTraffic
	now        func() time.Time
}

func newOutboundTrafficTracker() *outboundTrafficTracker {
	return &outboundTrafficTracker{
		prev:     map[string]outboundCounters{},
		snapshot: map[string]OutboundTraffic{},
		now:      time.Now,
	}
}

// Sample returns per-group traffic. dae reports cumulative bytes, so rates are
// derived from the delta between consecutive samples. A changed counter_since
// (dae restart) or the first sample becomes a new baseline with zero rates.
func (t *outboundTrafficTracker) Sample(running, mockMode bool) map[string]OutboundTraffic {
	if mockMode || !running {
		return map[string]OutboundTraffic{}
	}

	list, err := fetchNativeOutbounds()
	now := time.Now()
	if t.now != nil {
		now = t.now()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil {
		return cloneOutboundTraffic(t.snapshot)
	}

	reset := t.lastSample.IsZero()
	if list.CounterSince != "" && t.lastSince != "" && list.CounterSince != t.lastSince {
		reset = true
	}
	elapsed := 0.0
	if !t.lastSample.IsZero() {
		elapsed = now.Sub(t.lastSample).Seconds()
		if elapsed <= 0 {
			reset = true
		}
	}

	nextPrev := make(map[string]outboundCounters, len(list.Outbounds))
	snapshot := make(map[string]OutboundTraffic, len(list.Outbounds))
	for _, item := range list.Outbounds {
		if item.Kind != "group" || strings.TrimSpace(item.Name) == "" {
			continue
		}
		cur := outboundCounters{
			upload:   nativeUint64(item.UploadBytes),
			download: nativeUint64(item.DownloadBytes),
		}
		nextPrev[item.Name] = cur
		traffic := OutboundTraffic{
			TotalUpload:   int64(cur.upload),
			TotalDownload: int64(cur.download),
			ActiveConns:   item.ActiveConnections,
		}
		if !reset && elapsed > 0 {
			if old, ok := t.prev[item.Name]; ok {
				traffic.UploadBps = int64(float64(nativeDelta(cur.upload, old.upload)) / elapsed)
				traffic.DownloadBps = int64(float64(nativeDelta(cur.download, old.download)) / elapsed)
			}
		}
		snapshot[item.Name] = traffic
	}

	t.prev = nextPrev
	t.lastSample = now
	t.lastSince = list.CounterSince
	t.snapshot = snapshot
	return cloneOutboundTraffic(snapshot)
}

func fetchNativeOutbounds() (nativeOutboundsResponse, error) {
	var out nativeOutboundsResponse
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, nativeOutboundsURL, nil)
	if err != nil {
		return out, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, &httpStatusError{StatusCode: resp.StatusCode}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

type httpStatusError struct {
	StatusCode int
}

func (e *httpStatusError) Error() string {
	return "unexpected HTTP status " + http.StatusText(e.StatusCode)
}

func cloneOutboundTraffic(src map[string]OutboundTraffic) map[string]OutboundTraffic {
	if len(src) == 0 {
		return map[string]OutboundTraffic{}
	}
	out := make(map[string]OutboundTraffic, len(src))
	for key, value := range src {
		out[key] = value
	}
	return out
}
