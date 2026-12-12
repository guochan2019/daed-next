package prober

import (
	"bytes"
	"context"
	"crypto/sha256"
	"daed-next/internal/model"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type nativeClient struct {
	base, token string
	http        *http.Client
}

func discoverNative(ctx context.Context) *nativeClient {
	// Native probes measure a full HTTP request and are opt-in.  daed-next adds
	// the loopback dae API for daemon statistics, so defaulting to 127.0.0.1:9527
	// here would silently replace the panel's TCP latency probe on every install
	// and make all nodes appear slower.
	addr := strings.TrimSpace(os.Getenv("DAESTUDIO_DAE_API_ADDR"))
	if addr == "" {
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return nil
	}
	c := &nativeClient{"http://" + addr, os.Getenv("DAESTUDIO_DAE_API_TOKEN"), &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	var caps struct {
		Resources struct{ Probes struct{ Available bool } }
	}
	if _, err = c.request(ctx, "GET", "/capabilities", nil, &caps); err != nil || !caps.Resources.Probes.Available {
		return nil
	}
	return c
}

func (c *nativeClient) request(ctx context.Context, method, path string, body []byte, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api/v1"+path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return resp.StatusCode, fmt.Errorf("dae HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

func (c *nativeClient) probe(parent context.Context, n model.Node) (Result, bool) {
	r := Result{ID: n.ID, CheckedAt: time.Now().Format(time.RFC3339), Method: "http", Status: "error"}
	ctx, cancel := context.WithTimeout(parent, 9*time.Second)
	defer cancel()
	sum := sha256.Sum256([]byte(n.URI))
	id := fmt.Sprintf("n_%x", sum[:6])
	var node struct{ ID string }
	status, err := c.request(ctx, "GET", "/nodes/"+id, nil, &node)
	if status == 404 {
		return r, false
	}
	if err != nil {
		r.Error = err.Error()
		return r, true
	}
	if node.ID != id {
		return r, false
	}
	body, _ := json.Marshal(map[string]any{"target": map[string]string{"type": "node", "node_id": id}, "kind": "http", "transport": []string{"tcp"}, "ip_version": "ipv4", "warmth": "cold"})
	var accepted struct {
		ID string `json:"operation_id"`
	}
	if _, err = c.request(ctx, "POST", "/probes", body, &accepted); err != nil {
		r.Error = err.Error()
		return r, true
	}
	if accepted.ID == "" {
		r.Error = "内核未返回测速任务编号"
		return r, true
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			r.Error = "内核测速等待超时"
			return r, true
		case <-ticker.C:
		}
		var op struct {
			Status string
			Result struct {
				Results []struct {
					Member      string `json:"member_id"`
					State, Kind string
					MS          *float64 `json:"latency_ms"`
					Error       string
				}
			}
		}
		if _, err = c.request(ctx, "GET", "/operations/"+url.PathEscape(accepted.ID), nil, &op); err != nil {
			r.Error = err.Error()
			return r, true
		}
		switch op.Status {
		case "queued", "running", "pending":
			continue
		case "succeeded":
			for _, row := range op.Result.Results {
				if row.Member != id || row.Kind != "http" {
					continue
				}
				if row.State == "healthy" && row.MS != nil && *row.MS >= 0 {
					return recordLatency(r, time.Duration(*row.MS*float64(time.Millisecond)), false), true
				}
				if row.Error != "" {
					r.Error = row.Error
					return r, true
				}
			}
		}
		r.Error = "内核未返回该节点的有效 HTTP 测量"
		return r, true
	}
}
