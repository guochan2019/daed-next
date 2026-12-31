package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"time"
)

// Optional, server-side and read-only. The browser never chooses a URL,
// supplies an upstream credential or receives the upstream response verbatim.
func honkConfigured() bool { return strings.TrimSpace(os.Getenv("DAESTUDIO_HONK_ADDR")) != "" }

type honkRuntime struct {
	Lifecycle struct {
		State string `json:"state"`
	} `json:"lifecycle"`
	Process struct {
		CPU *float64 `json:"cpu_percent"`
	} `json:"process"`
	Traffic struct {
		Connections struct {
			Total *json.Number `json:"total"`
		} `json:"connections"`
		Rates struct {
			Up   *json.Number `json:"upload_bytes_per_second"`
			Down *json.Number `json:"download_bytes_per_second"`
		} `json:"rates"`
	} `json:"traffic"`
}
type honkGroup struct {
	Name   string `json:"name"`
	Policy struct {
		Kind string `json:"kind"`
	} `json:"policy"`
	Members int `json:"member_count"`
}
type honkSummary struct {
	Version    string       `json:"version"`
	Runtime    honkRuntime  `json:"runtime"`
	Groups     []honkGroup  `json:"groups"`
	RSS        *json.Number `json:"memoryBytes"`
	CacheSize  *json.Number `json:"cacheSize"`
	CacheLimit *json.Number `json:"cacheLimit"`
	Missing    []string     `json:"missing,omitempty"`
}

func readHonk(ctx context.Context, address, secret string) (honkSummary, error) {
	var summary honkSummary
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || addr.Addr().Zone() != "" || addr.Port() == 0 {
		return summary, errors.New("Honk 仅支持本机回环地址和明确端口")
	}
	client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableCompression: true, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, dst any) error {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr.String()+"/api/v1/"+path, nil)
		if err != nil {
			return errors.New("Honk 请求无效")
		}
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		res, err := client.Do(req)
		if err != nil {
			return errors.New("无法连接本机 Honk，请检查 Native API 监听和端口")
		}
		defer res.Body.Close()
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return errors.New("Honk 拒绝访问，请检查服务端的 Native API 授权")
		}
		if res.StatusCode != 200 {
			return errors.New("Honk 接口不可用，请检查版本和编译选项")
		}
		const limit = 2 << 20
		body, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if e != nil || len(body) > limit || json.Unmarshal(body, dst) != nil {
			return errors.New("Honk 响应超限或格式不兼容")
		}
		return nil
	}
	var version struct {
		API struct {
			Name  string
			Major int
		}
		Engine struct{ Name, Version string }
	}
	if err = get("version", &version); err != nil {
		return summary, err
	}
	if version.API.Name != "daeuniverse/native" || version.API.Major != 1 || version.Engine.Name != "honk" || version.Engine.Version == "" {
		return summary, errors.New("该地址未提供 Honk Native API v1")
	}
	summary.Version = version.Engine.Version
	if err = get("runtime?detail=summary", &summary.Runtime); err != nil {
		return summary, err
	}
	if summary.Runtime.Lifecycle.State == "" {
		return summary, errors.New("未收到有效的 Honk 运行状态")
	}
	var memory struct {
		Process struct {
			RSS *json.Number `json:"rss_bytes"`
		}
	}
	var cache struct {
		Usage struct {
			Entries  *json.Number
			Capacity *json.Number `json:"entry_capacity"`
		}
	}
	if err = get("runtime/memory", &memory); err == nil {
		summary.RSS = memory.Process.RSS
	} else {
		summary.Missing = append(summary.Missing, "内存")
	}
	if err = get("dns/cache?limit=1", &cache); err == nil {
		summary.CacheSize, summary.CacheLimit = cache.Usage.Entries, cache.Usage.Capacity
	} else {
		summary.Missing = append(summary.Missing, "DNS 缓存")
	}
	if err = get("groups", &summary.Groups); err != nil {
		summary.Groups = nil
		summary.Missing = append(summary.Missing, "策略组")
	}
	return summary, nil
}

func (s *Server) handleHonkSummary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !honkConfigured() || s.mockMode {
		diagnosticError(w, 404, "未启用本机 Honk 观测")
		return
	}
	s.mu.RLock()
	protected := s.state.Auth.Enabled && s.isValidSessionLocked(strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), time.Now())
	s.mu.RUnlock()
	if !protected {
		diagnosticError(w, 403, "请先启用面板登录保护，再读取本机 Honk 状态")
		return
	}
	if !s.honkMu.TryLock() {
		diagnosticError(w, 429, "正在读取 Honk 状态")
		return
	}
	defer s.honkMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	result, err := readHonk(ctx, strings.TrimSpace(os.Getenv("DAESTUDIO_HONK_ADDR")), os.Getenv("DAESTUDIO_HONK_TOKEN"))
	if err != nil {
		diagnosticError(w, 502, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "summary": result})
}
