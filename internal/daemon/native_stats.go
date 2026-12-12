package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// nativeStatsURL is the loopback listener daed-next adds to config.dae.
// It is a variable so tests can point it at an httptest server.
var nativeStatsURL = "http://127.0.0.1:9527/api/v1/connections?type=all&limit=1000"

type nativeConnection struct {
	ID                     string  `json:"id"`
	Src                    string  `json:"src"`
	Dst                    string  `json:"dst"`
	UploadBytes            *string `json:"upload_bytes"`
	DownloadBytes          *string `json:"download_bytes"`
	UploadBytesPerSecond   *string `json:"upload_bytes_per_second"`
	DownloadBytesPerSecond *string `json:"download_bytes_per_second"`
}

type nativeConnectionList struct {
	TCP       []nativeConnection `json:"tcp"`
	UDP       []nativeConnection `json:"udp"`
	Truncated bool               `json:"truncated"`
}

// applyNativeStats fills the per-device counters that nf_conntrack used to
// provide. dae's native API is authoritative for userspace-forwarded flows;
// direct/pass-through traffic still has no per-flow bytes and is left at zero.
func applyNativeStats(s *clientSample, prev map[string]flowBytes, elapsed float64) bool {
	if s == nil {
		return false
	}
	list, err := fetchNativeConnections()
	if err != nil {
		return false
	}
	current := make(map[string]flowBytes, len(list.TCP)+len(list.UDP))
	conns := make([]nativeConnection, 0, len(list.TCP)+len(list.UDP))
	conns = append(conns, list.TCP...)
	conns = append(conns, list.UDP...)
	for _, c := range conns {
		ip, err := nativeSourceIP(c.Src)
		if err != nil || s.local[ip] {
			continue
		}
		dev := s.devices.device(ip)
		dev.ActiveConns++
		dev.Online = true

		key := c.ID
		if key == "" {
			key = c.Src + "|" + c.Dst
		}
		cur := flowBytes{tx: nativeUint64(c.UploadBytes), rx: nativeUint64(c.DownloadBytes)}
		old, known := prev[key]
		up := nativeDelta(cur.tx, old.tx)
		down := nativeDelta(cur.rx, old.rx)
		dev.TotalUpload += int64(up)
		dev.TotalDownload += int64(down)
		// dae's /connections endpoint does not populate the *_per_second
		// fields itself; derive rates from the byte delta between snapshots.
		// Skip the first observation of a flow to avoid a lifetime-burst spike.
		if known && elapsed > 0 {
			dev.UploadBps += int64(float64(up) / elapsed)
			dev.DownloadBps += int64(float64(down) / elapsed)
		}
		current[key] = cur
	}
	s.nativeFlows = current
	return true
}

func fetchNativeConnections() (nativeConnectionList, error) {
	var out nativeConnectionList
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, nativeStatsURL, nil)
	if err != nil {
		return out, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func nativeSourceIP(src string) (netip.Addr, error) {
	host, _, err := net.SplitHostPort(src)
	if err != nil {
		host = strings.Trim(src, "[]")
	}
	return netip.ParseAddr(host)
}

func nativeUint64(v *string) uint64 {
	if v == nil {
		return 0
	}
	n, err := strconv.ParseUint(strings.TrimSpace(*v), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func nativeDelta(cur, prev uint64) uint64 {
	if cur < prev {
		return 0
	}
	return cur - prev
}

func nativeRate(v *string) int64 {
	if v == nil {
		return 0
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(*v), 64)
	if err != nil {
		return 0
	}
	return int64(f)
}
