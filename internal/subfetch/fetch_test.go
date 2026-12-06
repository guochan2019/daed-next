package subfetch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A local curl double supplies the HTTP transcript. No provider URL is contacted.
func TestRedirectAndTransferContract(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
input=$(cat)
case " $* " in *" --noproxy * "*) ;; *) exit 6;; esac
case " $* " in *" --user-agent Shadowrocket "*) ;; *) exit 2;; esac
case "$input" in
 */first*) printf 'HTTP/1.1 302 Found\r\nLocation: /second\r\n\r\n'; exit 47;;
 */second*) printf 'HTTP/2 200\r\nSubscription-Userinfo: total=1000\r\n\r\ntrojan://x@edge.example:443#test';;
 */html*) printf 'HTTP/2 200\r\nContent-Type: text/html\r\n\r\n<html>login</html>';;
 */deny*) printf 'HTTP/2 403\r\n\r\n';;
 */tls*) echo 'certificate verification failed' >&2; exit 60;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	get := func(path string) (string, Reply, error) {
		return download(context.Background(), Request{"https://1.1.1.1/" + path, "Shadowrocket"})
	}
	body, meta, e := get("first")
	if e != nil || !strings.HasPrefix(body, "trojan://") || meta.UserInfo != "total=1000" {
		t.Fatal(body, meta, e)
	}
	for path, want := range map[string]string{"html": "HTTP 200 返回 HTML", "deny": "HTTP 403", "tls": "certificate verification failed"} {
		if _, _, e := get(path); e == nil || !strings.Contains(e.Error(), want) {
			t.Fatal(path, e)
		}
	}
}

func TestOpenWrtFetchFallback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		ubus         string
		expired      bool
		wantDownload bool
	}{
		{name: "missing ubus", wantDownload: true},
		{name: "unregistered method", ubus: "echo 'Method not found' >&2; exit 4", wantDownload: true},
		{name: "worker already started", ubus: "for job in \"$JOBS\"/sub-*; do : > \"$job/body\"; done; echo 'worker failed' >&2; exit 1"},
		{name: "deadline expired", expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin, jobs := t.TempDir(), t.TempDir()
			calls := filepath.Join(bin, "downloads")
			t.Setenv("PATH", bin)
			t.Setenv("JOBS", jobs)
			t.Setenv("DOWNLOADS", calls)
			if tc.ubus != "" {
				if err := os.WriteFile(filepath.Join(bin, "ubus"), []byte("#!/bin/sh\n"+tc.ubus+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			curl := "#!/bin/sh\necho called >> \"$DOWNLOADS\"\nprintf 'HTTP/1.1 200 OK\\r\\nSubscription-Userinfo: total=12\\r\\n\\r\\nsubscription-data'\n"
			if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0700); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if tc.expired {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancel()
			}
			body, reply, err := fetchOpenWrt(ctx, Request{URL: "https://1.1.1.1/sub", UA: "Shadowrocket"}, jobs)
			hits, readErr := os.ReadFile(calls)
			if tc.wantDownload {
				if err != nil || body != "subscription-data" || reply.Status != 200 || reply.UserInfo != "total=12" || readErr != nil || string(hits) != "called\n" {
					t.Fatalf("fallback: body=%q reply=%+v err=%v calls=%q readErr=%v", body, reply, err, hits, readErr)
				}
			} else {
				if err == nil || !strings.Contains(err.Error(), "订阅 ubus 调用失败") || !os.IsNotExist(readErr) {
					t.Fatalf("unexpected retry or error: %v (calls=%q, readErr=%v)", err, hits, readErr)
				}
				if tc.ubus != "" && !strings.Contains(err.Error(), "worker failed") {
					t.Fatalf("lost original ubus diagnostic: %v", err)
				}
			}
		})
	}
}
