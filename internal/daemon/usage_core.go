package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CoreUsage covers the outbound names present in the current generation.
// Dae preserves counters across reloads, but restarts reset the epoch.
type CoreUsage struct {
	Since        string          `json:"since"`
	DirectStatus string          `json:"directStatus"`
	Combined     bool            `json:"combined,omitempty"`
	Outbounds    []OutboundUsage `json:"outbounds"`
}

type OutboundUsage struct {
	Name     string `json:"name"`
	Upload   uint64 `json:"upload"`
	Download uint64 `json:"download"`
	Failures uint64 `json:"failures"`
}

// ReadCoreUsage only requests runtime counters from an explicitly configured
// local listener. Never send credentials to a proxy, remote host or redirect.
func ReadCoreUsage(ctx context.Context, addr, token string) (CoreUsage, error) {
	return ReadCoreUsageForRelay(ctx, addr, token, "")
}

// ReadCoreUsageForRelay accepts a recently confirmed disabled observer epoch
// for a managed relay-only listener. The caller bounds its age. A new dae
// counter epoch always requires fresh observer state.
func ReadCoreUsageForRelay(ctx context.Context, addr, token, disabledSince string) (CoreUsage, error) {
	endpoint, err := netip.ParseAddrPort(strings.TrimSpace(addr))
	if err != nil || !endpoint.Addr().IsLoopback() || endpoint.Addr().Zone() != "" || endpoint.Port() == 0 {
		return CoreUsage{}, errors.New("dae 统计接口仅支持本机回环 IP 和明确端口")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Both resources are plain loopback HTTP. RoundTrip does not follow
	// redirects and needs neither HTTP/2 state nor a persistent client.
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	transport := http.Transport{
		Protocols:              &protocols,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 16 << 10,
		MaxConnsPerHost:        1,
		ReadBufferSize:         512,
		WriteBufferSize:        256,
	}
	defer transport.CloseIdleConnections()

	baseURL := "http://" + endpoint.String() + "/api/v1/runtime/"
	invalid := errors.New("dae 出口统计格式不兼容或数据超限")
	get := func(resource string, read func(*json.Decoder, int64) bool) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+resource, nil)
		if err != nil {
			return errors.New("dae 统计地址无效")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := transport.RoundTrip(req)
		if err != nil {
			return errors.New("无法连接本机 dae 统计接口")
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("dae 统计接口鉴权失败")
		case http.StatusOK:
		default:
			return errors.New("dae 统计接口不可用，请检查内核版本与 API 设置")
		}
		const limit = 256 << 10
		if res.ContentLength > limit {
			return invalid
		}
		body := &io.LimitedReader{R: res.Body, N: limit + 1}
		decoder := json.NewDecoder(body)
		if !read(decoder, res.ContentLength) {
			return invalid
		}
		// Reject concatenated JSON values and excess trailing whitespace,
		// including chunked responses with no advertised length.
		if _, err := decoder.Token(); err != io.EOF || body.N == 0 {
			return invalid
		}
		return nil
	}

	var usage CoreUsage
	if err := get("outbounds", usage.decodeOutbounds); err != nil {
		return CoreUsage{}, err
	}

	hasDirect := slices.ContainsFunc(usage.Outbounds, func(row OutboundUsage) bool { return row.Name == "direct" })
	// A combined snapshot takes precedence over any earlier relay hint.
	// Fall back to the standard endpoint on invalid observer metadata.
	switch usage.DirectStatus {
	case "disabled", "partial":
		usage.Combined = true
		return usage, nil
	case "active":
		if hasDirect {
			usage.Combined = true
			return usage, nil
		}
	case "":
		if disabledSince != "" && disabledSince == usage.Since {
			usage.DirectStatus = "disabled"
			return usage, nil
		}
	}

	usage.DirectStatus = "unavailable"
	// The direct row already includes kernel counters if attached. Only read
	// observer health here. Never double-count those bytes or forward errors.
	var direct struct {
		Enabled   *bool   `json:"enabled"`
		Attached  *bool   `json:"attached"`
		LastError *string `json:"last_error"`
	}
	if get("direct-stats", func(dec *json.Decoder, _ int64) bool { return dec.Decode(&direct) == nil }) == nil && direct.Enabled != nil {
		switch {
		case !*direct.Enabled:
			usage.DirectStatus = "disabled"
		case !hasDirect || direct.Attached == nil || !*direct.Attached || (direct.LastError != nil && *direct.LastError != ""):
			usage.DirectStatus = "partial"
		default:
			usage.DirectStatus = "active"
		}
	}
	return usage, nil
}

const maxUsageOutbounds = 256

// Decode one outbound at a time, keeping only the public numeric counters.
// Decoding the whole array first would retain the raw response and a second
// set of string-valued counters for every group.
func (usage *CoreUsage) decodeOutbounds(dec *json.Decoder, size int64) bool {
	delim := func(want json.Delim) bool {
		t, err := dec.Token()
		return err == nil && t == want
	}
	if !delim('{') {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		switch key {
		case "counter_since":
			if usage.Since != "" || dec.Decode(&usage.Since) != nil {
				return false
			}
		case "daestudio_direct_status":
			var status json.RawMessage
			if dec.Decode(&status) != nil {
				return false
			}
			if usage.DirectStatus != "" || json.Unmarshal(status, &usage.DirectStatus) != nil || usage.DirectStatus == "" {
				// A duplicate, malformed or empty field is not equivalent to
				// an omitted field. Do not let it activate the relay shortcut.
				usage.DirectStatus = "unavailable"
			}
		case "outbounds":
			if usage.Outbounds != nil || !delim('[') {
				return false
			}
			// A normal dae row is around 140 bytes. Use Content-Length
			// only as a bounded hint. Chunked responses start small too.
			hint := min(maxUsageOutbounds, max(4, int(size/128)))
			usage.Outbounds = make([]OutboundUsage, 0, hint)
			type wireRow struct {
				Name     string `json:"name"`
				Upload   string `json:"upload_bytes"`
				Download string `json:"download_bytes"`
				Failures string `json:"errors"`
			}
			var row wireRow
			for dec.More() {
				// Reset all fields so a missing counter can never inherit one.
				row = wireRow{}
				if len(usage.Outbounds) >= maxUsageOutbounds || dec.Decode(&row) != nil || strings.TrimSpace(row.Name) == "" {
					return false
				}
				up, e1 := strconv.ParseUint(row.Upload, 10, 64)
				down, e2 := strconv.ParseUint(row.Download, 10, 64)
				failures, e3 := strconv.ParseUint(row.Failures, 10, 64)
				if e1 != nil || e2 != nil || e3 != nil {
					return false
				}
				// Large native replies are usually chunked. Grow in a few
				// bounded steps to avoid repeated copies and overshooting 256.
				if n := len(usage.Outbounds); n == cap(usage.Outbounds) {
					rows := make([]OutboundUsage, n, min(maxUsageOutbounds, 3*n+4))
					copy(rows, usage.Outbounds)
					usage.Outbounds = rows
				}
				usage.Outbounds = append(usage.Outbounds, OutboundUsage{Name: row.Name, Upload: up, Download: down, Failures: failures})
			}
			if !delim(']') {
				return false
			}
		default:
			var discard json.RawMessage
			if dec.Decode(&discard) != nil {
				return false
			}
		}
	}
	if !delim('}') || usage.Outbounds == nil {
		return false
	}
	if _, err := time.Parse(time.RFC3339, usage.Since); err != nil {
		return false
	}
	// Sort byte-sized indices on the stack. This preserves the wire order
	// without allocating a map or copying all the string headers.
	var order [maxUsageOutbounds]uint8
	rows := usage.Outbounds
	for i := range rows {
		order[i] = uint8(i)
	}
	slices.SortFunc(order[:len(rows)], func(i, j uint8) int {
		return strings.Compare(rows[i].Name, rows[j].Name)
	})
	for i := 1; i < len(rows); i++ {
		if rows[order[i-1]].Name == rows[order[i]].Name {
			return false
		}
	}
	return true
}
