package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"daed-next/internal/compiler"
	"daed-next/internal/model"
)

func TestTraceRevisionAndConcurrency(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	req := map[string]any{"input": compiler.TraceInput{Domain: "example.test", Destination: "192.0.2.1", Protocol: "tcp", Port: 443}, "revision": "outdated"}
	check := func(expected int) {
		t.Helper()
		r := doJSON(t, h, "POST", "/api/v1/routing/trace", req, nil)
		if r.Code != expected {
			t.Errorf("expected %d, got %d %.100s", expected, r.Code, r.Body.String())
		}
	}
	check(409)
	req["revision"] = s.state.Revision
	check(200)
	s.traceMu.Lock()
	defer s.traceMu.Unlock()
	check(429)
}

func TestTraceDraftDoesNotSaveOrDial(t *testing.T) {
	s, h, _, _ := newTestServer(t)
	st := s.state.Clone()
	st.DirectWithoutNodes = false
	st.IPv6Proxy = true
	st.Routing = model.RoutingConfig{Mode: "dsl", RawDSL: "domain(suffix:example.test) && !dport(80) -> block\nfallback: direct"}
	r := doJSON(t, h, http.MethodPost, "/api/v1/routing/trace", map[string]any{"state": st, "input": compiler.TraceInput{Domain: "docs.example.test", Port: 443, Protocol: "tcp"}}, nil)
	var out struct{ Trace compiler.RoutingTrace }
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Trace.Outbound != "block" || s.state.Routing.RawDSL == st.Routing.RawDSL {
		t.Fatalf("draft trace: %d %.300s", r.Code, r.Body.String())
	}
	s.state.Auth.Enabled = true
	for _, path := range []string{"/api/v1/routing/trace", "/api/v1/dns/query"} {
		if r := doJSON(t, h, "POST", path, nil, nil); r.Code != 401 {
			t.Errorf("unprotected diagnostics %s: %d", path, r.Code)
		}
	}
}

func TestDiagnosticResolvers(t *testing.T) {
	_, h, _, _ := newTestServer(t)
	for host, status := range map[string]int{"bad host": 400, "127.0.0.1": 400, "example.test": 503, "a..b": 400, "https://example.test": 400} {
		r := doJSON(t, h, "POST", "/api/v1/dns/query", map[string]string{"domain": host, "type": "A", "resolver": "system"}, nil)
		if r.Code != status {
			t.Errorf("%s: %d", host, r.Code)
		}
	}
	for in, want := range map[string]string{"0.0.0.0:53": "127.0.0.1:53", "[::]:5353": "[::1]:5353", "192.168.0.1:53": "", "127.0.0.1:0": "", "server:53": "", "[fe80::1%en0]:53": ""} {
		actual, _ := localDNSAddr(model.DNSConfig{Bind: in})
		if actual != want {
			t.Errorf("bind %s yielded %s", in, actual)
		}
	}
}

// A local fixture supplies both families. No upstream or external DNS is used.
func TestDiagnosticLookup(t *testing.T) {
	sock, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, peer, e := sock.ReadFrom(buf)
			if e != nil {
				return
			}
			if n < 18 {
				continue
			}
			i := 12
			for i < n && buf[i] != 0 {
				i += int(buf[i]) + 1
			}
			if i+5 > n {
				continue
			}
			kind := binary.BigEndian.Uint16(buf[i+1:])
			data := net.ParseIP("192.0.2.12").To4()
			if kind == 28 {
				data = net.ParseIP("2001:db8::12").To16()
			}
			resp := append([]byte{}, buf[:i+5]...)
			copy(resp[2:], []byte{0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0})
			resp = append(resp, 0xc0, 0x0c, 0, byte(kind), 0, 1, 0, 0, 0, 10, 0, byte(len(data)))
			_, _ = sock.WriteTo(append(resp, data...), peer)
		}
	}()
	for family, ip := range map[string]string{"A": "192.0.2.12", "AAAA": "2001:db8::12"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		records, e := lookupDNS(ctx, "service.example.test", family, sock.LocalAddr().String())
		cancel()
		if e != nil || strings.Join(records, ",") != ip {
			t.Errorf("%s failed: %v %v", family, records, e)
		}
	}
}
