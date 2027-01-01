package daemon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

const usageFixture = `{
    "observed_at":"2026-12-31T00:01:00Z",
    "counter_since":"2026-12-01T08:00:00+08:00",
    "outbounds":[
        {"name":"direct","kind":"builtin","upload_bytes":"200","download_bytes":"900","errors":"0","total_connections":"2"},
        {"name":"游戏","kind":"group","upload_bytes":"18446744073709551615","download_bytes":"7654321","errors":"4"}
    ]
}`

func TestReadCoreUsage(t *testing.T) {
	for _, tc := range []struct{ want, status string }{
		{"active", `{"enabled":true,"attached":true,"up_bytes":"100","down_bytes":"800","last_error":null}`},
		{"disabled", `{"enabled":false,"attached":false}`},
		{"partial", `{"enabled":true,"attached":false}`},
		{"partial", `{"enabled":true,"attached":true,"last_error":"private error"}`},
		{"unavailable", `{}`},
		{"unavailable", ""},
	} {
		t.Run(tc.want, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test-only" {
					t.Error("unexpected method or authorization")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/api/v1/runtime/outbounds":
					fmt.Fprint(w, usageFixture)
				case "/api/v1/runtime/direct-stats":
					if tc.status == "" {
						http.NotFound(w, r)
						return
					}
					fmt.Fprint(w, tc.status)
				default:
					t.Errorf("unexpected path %q", r.URL.Path)
				}
			}))
			defer server.Close()
			sample, err := ReadCoreUsage(context.Background(), server.Listener.Addr().String(), "test-only")
			if err != nil || sample.Since != "2026-12-01T08:00:00+08:00" || sample.DirectStatus != tc.want || len(sample.Outbounds) != 2 {
				t.Fatalf("sample = %+v, err = %v", sample, err)
			}
			if sample.Outbounds[0] != (OutboundUsage{Name: "direct", Upload: 200, Download: 900}) {
				t.Fatal("direct counters must not be added a second time")
			}
			if sample.Outbounds[1] != (OutboundUsage{Name: "游戏", Upload: ^uint64(0), Download: 7654321, Failures: 4}) {
				t.Fatal("unexpected group counters")
			}
		})
	}
}

func TestReadCoreUsageRejectsInvalidResponses(t *testing.T) {
	for _, input := range []string{
		`{}`,
		usageFixture + `[]`,
		strings.ReplaceAll(usageFixture, "2026-12-01", "invalid"),
		strings.ReplaceAll(usageFixture, "游戏", "direct"),
		strings.ReplaceAll(usageFixture, "18446744073709551615", "18446744073709551616"),
		strings.ReplaceAll(usageFixture, `"7654321"`, `"-1"`),
		strings.ReplaceAll(usageFixture, "errors", "ignored"),
		usageFixture + strings.Repeat(" ", 256<<10),
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected authorization")
			}
			fmt.Fprint(w, input)
		}))
		sample, err := ReadCoreUsage(context.Background(), server.Listener.Addr().String(), "")
		server.Close()
		if err == nil || sample.Outbounds != nil {
			t.Fatal("accepted invalid counters")
		}
	}
}

func TestCoreUsageLocalOnly(t *testing.T) {
	for _, addr := range []string{"", "localhost:9527", "127.0.0.1:0", "192.0.2.1:8080", "[::1%lo0]:9527", "http://127.0.0.1:9527", "127.0.0.1:9527/path"} {
		if _, err := ReadCoreUsage(context.Background(), addr, ""); err == nil || !strings.Contains(err.Error(), "回环") {
			t.Fatalf("address %q not rejected locally", addr)
		}
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer target.Close()
	for _, code := range []int{http.StatusTemporaryRedirect, http.StatusUnauthorized, http.StatusInternalServerError} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL)
			http.Error(w, "private-body", code)
		}))
		_, err := ReadCoreUsage(context.Background(), server.Listener.Addr().String(), "private-token")
		server.Close()
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("unexpected failure: %v", err)
		}
	}
}

func outboundFixture(count int) []byte {
	var b strings.Builder
	b.WriteString(`{"observed_at":"2026-12-31T00:01:00Z","counter_since":"2026-12-01T08:00:00+08:00","outbounds":[`)
	for i := 0; i < count; i++ {
		name, kind := "direct", "builtin"
		if i > 0 {
			b.WriteByte(',')
			name, kind = fmt.Sprintf("group-%03d", i), "group"
		}
		fmt.Fprintf(&b, `{"name":"%s","kind":"%s","active_connections":"2","total_connections":"12497","upload_bytes":"123456789","download_bytes":"987654321","errors":"3"}`, name, kind)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func BenchmarkReadCoreUsage(b *testing.B) {
	for _, count := range []int{4, 256} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			data := outboundFixture(count)
			status := []byte(`{"enabled":true,"attached":true,"last_error":null}`)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/runtime/outbounds" {
					_, _ = w.Write(data)
					return
				}
				_, _ = w.Write(status)
			}))
			defer server.Close()
			address := server.Listener.Addr().String()
			b.ReportAllocs()
			for b.Loop() {
				usage, err := ReadCoreUsage(context.Background(), address, "test-only")
				if err != nil || len(usage.Outbounds) != count || usage.DirectStatus != "active" {
					b.Fatalf("count=%d error=%v", len(usage.Outbounds), err)
				}
			}
		})
	}
}

func TestReadCoreUsageStreamingBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       int
	}{
		{"limit", string(outboundFixture(256)), 256},
		{"empty", string(outboundFixture(0)), 0},
		{"too many", string(outboundFixture(257)), -1},
		{"duplicate array", strings.Replace(usageFixture, `"outbounds":`, `"outbounds":[],"outbounds":`, 1), -1},
		{"missing late field", strings.Replace(usageFixture, `"errors":"4"`, `"ignored":"4"`, 1), -1},
		{"trailing JSON", usageFixture + " null", -1},
		{"oversized trailing whitespace", usageFixture + strings.Repeat(" ", 256<<10), -1},
		{"truncated", usageFixture[:len(usageFixture)-3], -1},
		{"ignored metadata", strings.Replace(usageFixture, `"observed_at"`, `"future":{"names":["direct","proxy"]},"observed_at"`, 1), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/runtime/outbounds" {
					http.NotFound(w, r)
					return
				}
				w.(http.Flusher).Flush() // no Content-Length
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			got, err := ReadCoreUsage(context.Background(), server.Listener.Addr().String(), "")
			if tc.want < 0 {
				if err == nil || got.Outbounds != nil {
					t.Fatal("returned invalid or partial counters")
				}
			} else if err != nil || got.Outbounds == nil || len(got.Outbounds) != tc.want {
				t.Fatalf("unexpected groups: %d, error=%v", len(got.Outbounds), err)
			}
		})
	}
}

func TestUsageCounterSourceAndHealth(t *testing.T) {
	const epoch = "2026-12-01T08:00:00+08:00"
	for _, tc := range []struct {
		title, field, hint, status string
		fallback, omitDirect       bool
	}{
		{"inline enabled", "\"daestudio_direct_status\":\"active\",", epoch, "active", false, false},
		{"inline partial", "\"daestudio_direct_status\":\"partial\",", epoch, "partial", false, false},
		{"inline disabled", "\"daestudio_direct_status\":\"disabled\",", "", "disabled", false, false},
		{"managed relay", "", epoch, "disabled", false, false},
		{"new process", "", "2026-12-02T08:00:00+08:00", "active", true, false},
		{"normal poll", "", "", "active", true, false},
		{"malformed extension", "\"daestudio_direct_status\":true,", epoch, "active", true, false},
		{"empty extension", "\"daestudio_direct_status\":null,", epoch, "active", true, false},
		{"unknown extension", "\"daestudio_direct_status\":\"other\",", epoch, "active", true, false},
		{"duplicate status", "\"daestudio_direct_status\":\"active\",\"daestudio_direct_status\":\"disabled\",", epoch, "active", true, false},
		{"missing direct", "\"daestudio_direct_status\":\"active\",", epoch, "partial", true, true},
	} {
		t.Run(tc.title, func(t *testing.T) {
			body := "{" + tc.field + usageFixture[1:]
			if tc.omitDirect {
				body = strings.Replace(body, "direct\"", "other\"", 1)
			}
			var checks atomic.Int32
			h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/runtime/outbounds" {
					fmt.Fprint(w, body)
					return
				}
				checks.Add(1)
				fmt.Fprint(w, "{\"enabled\":true,\"attached\":true}")
			}))
			defer h.Close()
			u, err := ReadCoreUsageForRelay(context.Background(), h.Listener.Addr().String(), "", tc.hint)
			if err != nil || u.DirectStatus != tc.status || u.Combined != (tc.field != "" && !tc.fallback) || (checks.Load() != 0) != tc.fallback || u.Outbounds[0].Download != 900 {
				t.Fatalf("got %+v (%v), checks=%d", u, err, checks.Load())
			}
		})
	}
}

func TestUsageCoreVersionRestrictions(t *testing.T) {
	if coreBaseVersion(usageCoreVersion) != "v2.1.3" || coreBaseVersion("v2.1.3-other") != "v2.1.3-other" {
		t.Fatal("unexpected version normalization")
	}
	for _, v := range []string{"v2.1.3", usageCoreVersion, "v2.1.3-daestudio.2", "v2.1.3-local", "invalid", ""} {
		stable := v == "v2.1.3"
		if validCoreInstall(v, "", false) != (stable || v == usageCoreVersion) ||
			validCoreInstall(v, "v2.1.3", true) != stable || validCoreInstall(v, v, true) != stable ||
			validCoreInstall(v, "latest", true) != stable || validCoreInstall(v, "latest", false) ||
			validCoreInstall(v, "v2.1.4", true) || validCoreInstall(v, "", true) {
			t.Fatalf("wrong acceptance for %q", v)
		}
	}
}
