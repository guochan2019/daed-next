package prober

import (
	"context"
	"net/http"
	"sync"
	"time"

	"daed-next/internal/model"
)

// Result holds the active latency check result for one node.
type Result struct {
	ID        string `json:"id"`
	Method    string `json:"method"`
	Status    string `json:"status"`
	LatencyMs int    `json:"latencyMs"`
	Alive     bool   `json:"alive"`
	CheckedAt string `json:"checkedAt"`
	Error     string `json:"error,omitempty"`
}

// SiteCheck holds real-world end-to-end connectivity probe result from the router.
type SiteCheck struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	OK        bool   `json:"ok"`
	Status    int    `json:"status"`
	LatencyMs int    `json:"latencyMs"`
}

// ProbeNodes uses dae's native HTTP check only when explicitly configured via
// DAESTUDIO_DAE_API_ADDR. The default TCP entry probe stays the panel baseline.
func ProbeNodes(ctx context.Context, nodes []model.Node, timeout time.Duration, mark int) []Result {
	if len(nodes) == 0 {
		return []Result{}
	}
	native := discoverNative(ctx)
	if native == nil {
		return runEntryBatch(ctx, nodes, timeout, mark)
	}
	results := make([]Result, len(nodes))
	parallel(ctx, len(nodes), 4, func(i int) {
		if result, handled := native.probe(ctx, nodes[i]); handled {
			results[i] = result
		}
	})
	var fallback []model.Node
	var indices []int
	for i, r := range results {
		if r.Status == "" {
			fallback = append(fallback, nodes[i])
			indices = append(indices, i)
		}
	}
	if len(fallback) > 0 {
		for j, r := range runEntryBatch(ctx, fallback, timeout, mark) {
			results[indices[j]] = r
		}
	}
	return results
}

func parallel(ctx context.Context, count, limit int, work func(int)) {
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range min(limit, count) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				work(i)
			}
		}()
	}
send:
	for i := range count {
		select {
		case <-ctx.Done():
			break send
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
}

// ProbeConnectivity tests real HTTP/HTTPS connectivity from the router to domestic and global endpoints.
func ProbeConnectivity() []SiteCheck {
	targets := []SiteCheck{
		{ID: "cn", Name: "国内直连 · 百度", URL: "https://www.baidu.com"},
		{ID: "cf", Name: "海外连通 · Cloudflare", URL: "http://cp.cloudflare.com"},
		{ID: "google", Name: "Google", URL: "https://www.google.com/generate_204"},
		{ID: "github", Name: "GitHub", URL: "https://github.com"},
	}

	client := &http.Client{
		Timeout: 4500 * time.Millisecond,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			t0 := time.Now()
			req, err := http.NewRequest("HEAD", targets[idx].URL, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; DaeStudio Connectivity Check)")
			resp, err := client.Do(req)
			ms := int(time.Since(t0).Milliseconds())
			if err != nil {
				targets[idx].OK = false
				targets[idx].LatencyMs = 0
				return
			}
			_ = resp.Body.Close()
			if ms < 1 {
				ms = 1
			}
			targets[idx].Status = resp.StatusCode
			targets[idx].OK = resp.StatusCode > 0 && resp.StatusCode < 500
			targets[idx].LatencyMs = ms
		}(i)
	}
	wg.Wait()
	return targets
}
