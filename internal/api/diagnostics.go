package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"daed-next/internal/compiler"
	"daed-next/internal/model"
)

func diagnosticError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func (s *Server) handleRoutingTrace(w http.ResponseWriter, r *http.Request) {
	if !s.traceMu.TryLock() {
		diagnosticError(w, 429, "已有分流模拟正在运行，请稍后再试")
		return
	}
	defer s.traceMu.Unlock()
	var req struct {
		State    *model.AppState     `json:"state"`
		Revision string              `json:"revision"`
		Input    compiler.TraceInput `json:"input"`
	}
	if decodeJSONBody(w, r, largeBodyLimit, &req) != nil {
		diagnosticError(w, 400, "分流模拟参数无效")
		return
	}
	// An unchanged page only sends a revision. Avoid decoding thousands
	// of subscription nodes for each replay and reject stale revisions.
	if req.State == nil {
		s.mu.RLock()
		if req.Revision == "" || req.Revision != s.state.Revision {
			s.mu.RUnlock()
			diagnosticError(w, 409, "配置已更新，请刷新页面再模拟")
			return
		}
		st := s.state.Clone()
		s.mu.RUnlock()
		req.State = &st
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	cfg := s.renderConfig(*req.State)
	lookup, closeFiles := s.mgr.OpenTraceGeo(ctx, cfg)
	defer closeFiles()
	trace, e := compiler.TraceRouting(cfg, req.Input, lookup)
	if e != nil {
		diagnosticError(w, 400, e.Error())
		return
	}
	if ctx.Err() != nil {
		diagnosticError(w, 503, "模拟超时，请减少规则数量或稍后再试")
		return
	}
	if err := s.validateOutbounds(*req.State); err != nil {
		diagnosticError(w, 400, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "trace": trace})
}

// A client can choose a resolver type but cannot pass a server or a port.
func localDNSAddr(dns model.DNSConfig) (string, error) {
	if dns.Mode == "dsl" {
		dns = compiler.ParseDNSDSL(dns.RawDSL)
	}
	addr, err := netip.ParseAddrPort(strings.TrimSpace(dns.Bind))
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" {
		return "", fmt.Errorf("未配置可用的本机 dae DNS 监听地址")
	}
	ip := addr.Addr().Unmap()
	if ip.IsUnspecified() {
		if ip.Is4() {
			ip = netip.MustParseAddr("127.0.0.1")
		} else {
			ip = netip.IPv6Loopback()
		}
	}
	if !ip.IsLoopback() {
		return "", fmt.Errorf("仅支持回环或通配监听地址，请核对已保存的 DNS 配置")
	}
	return netip.AddrPortFrom(ip, addr.Port()).String(), nil
}

func lookupDNS(ctx context.Context, host, record, addr string) ([]string, error) {
	family := "ip4"
	if record == "AAAA" {
		family = "ip6"
	}
	var dialed atomic.Bool
	resolver := net.DefaultResolver
	if addr != "" {
		resolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialed.Store(true)
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}}
	}
	ips, err := resolver.LookupNetIP(ctx, family, host+".")
	if addr != "" && !dialed.Load() {
		return nil, fmt.Errorf("本机解析已处理该域名，未向 dae 发出查询")
	}
	if err != nil {
		var dnsErr *net.DNSError
		switch {
		case ctx.Err() != nil || errors.As(err, &dnsErr) && dnsErr.Timeout():
			return nil, fmt.Errorf("解析超时，请检查 DNS 服务")
		case errors.As(err, &dnsErr) && dnsErr.IsNotFound:
			return nil, fmt.Errorf("域名不存在或没有该类型的记录")
		default:
			return nil, fmt.Errorf("查询失败，请检查所选解析器和网络状态")
		}
	}
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out, nil
}

func (s *Server) handleDNSQuery(w http.ResponseWriter, r *http.Request) {
	var req struct{ Domain, Type, Resolver string }
	if decodeJSONBody(w, r, 2048, &req) != nil {
		diagnosticError(w, 400, "查询参数无效")
		return
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.Domain), "."))
	if !compiler.ValidHostName(host) || !strings.Contains(host, ".") ||
		(req.Type != "A" && req.Type != "AAAA") || (req.Resolver != "system" && req.Resolver != "dae") {
		diagnosticError(w, 400, "请填写完整域名，并选择 A 或 AAAA 记录及解析器")
		return
	}
	if s.mockMode {
		diagnosticError(w, 503, "本地预览已禁用实际 DNS 查询")
		return
	}
	if !s.dnsQueryMu.TryLock() {
		diagnosticError(w, 429, "已有查询正在进行，请稍后再试")
		return
	}
	defer s.dnsQueryMu.Unlock()
	stats := s.mgr.Stats()
	if stats.MockMode {
		diagnosticError(w, 503, "本地预览已禁用实际 DNS 查询")
		return
	}
	var addr string
	if req.Resolver == "dae" {
		if !stats.Running {
			diagnosticError(w, 503, "dae 未运行")
			return
		}
		s.mu.RLock()
		dns := s.state.DNS
		s.mu.RUnlock()
		var err error
		addr, err = localDNSAddr(dns)
		if err != nil {
			diagnosticError(w, 400, err.Error())
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	answers, err := lookupDNS(ctx, host, req.Type, addr)
	result := map[string]any{"ok": err == nil, "domain": host, "type": req.Type, "resolver": req.Resolver, "answers": answers, "elapsedMs": time.Since(start).Milliseconds()}
	if err != nil {
		result["error"] = err.Error()
	}
	writeJSON(w, 200, result)
}
