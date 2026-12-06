// Package subfetch downloads subscription bodies without delegating destination DNS to curl.
package subfetch

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const limit = 8 << 20
const jobRoot = "/var/run/daestudio"
const Method = "fetch_subscription"

type Request struct {
	URL string `json:"url"`
	UA  string `json:"ua"`
}
type Reply struct {
	UserInfo string `json:"userinfo,omitempty"`
	Status   int    `json:"status,omitempty"`
	Error    string `json:"error,omitempty"`
}

var (
	privateCarrier   = netip.MustParsePrefix("100.64.0.0/10")
	nat64Prefix      = netip.MustParsePrefix("64:ff9b::/96")
	sixToFourPrefix  = netip.MustParsePrefix("2002::/16")
	teredoPrefix     = netip.MustParsePrefix("2001::/32")
	reservedV4Prefix = netip.MustParsePrefix("240.0.0.0/4")
	benchV4Prefix    = netip.MustParsePrefix("198.18.0.0/15")
	ietfProtoPrefix  = netip.MustParsePrefix("192.0.0.0/24")
)
var jobName = regexp.MustCompile(`^sub-[0-9]+$`)
var secrets = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://[^\s<>"']+|(?:token|password|secret|key)\s*[:=]\s*[^\s,;]+)`)

func Summary(body string) string {
	text := strings.Join(strings.Fields(secrets.ReplaceAllString(body, "[已隐藏]")), " ")
	r := []rune(text)
	if len(r) > 100 {
		r = r[:100]
	}
	return string(r)
}

func destination(ctx context.Context, u *url.URL) ([]netip.Addr, string, error) {
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || strings.Contains(u.Hostname(), "%") {
		return nil, "", errors.New("订阅地址须为 HTTP(S) 公网地址")
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return nil, "", errors.New("订阅端口无效")
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if e != nil {
		return nil, "", fmt.Errorf("DNS 解析失败：%w", e)
	}
	if len(ips) == 0 {
		return nil, "", errors.New("DNS 未返回地址")
	}
	var v4, v6 []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() ||
			privateCarrier.Contains(ip) ||
			nat64Prefix.Contains(ip) ||
			sixToFourPrefix.Contains(ip) ||
			teredoPrefix.Contains(ip) ||
			reservedV4Prefix.Contains(ip) ||
			benchV4Prefix.Contains(ip) ||
			ietfProtoPrefix.Contains(ip) {
			return nil, "", errors.New("禁止访问本机或内网私有地址 (SSRF 防护)")
		}
		if ip.Is4() {
			v4 = append(v4, ip)
		} else {
			v6 = append(v6, ip)
		}
	}
	return append(v4, v6...), port, nil
}

// Stop curl at each redirect so the next destination undergoes the same DNS checks.
func download(ctx context.Context, req Request) (string, Reply, error) {
	var meta Reply
	u, e := url.Parse(req.URL)
	if e != nil {
		return "", meta, errors.New("订阅 URL 无效")
	}
	if strings.IndexFunc(req.UA, unicode.IsControl) >= 0 || len(req.UA) > 512 {
		return "", meta, errors.New("无效 User-Agent")
	}
	for hop := 0; hop < 6; hop++ {
		ips, port, e := destination(ctx, u)
		if e != nil {
			return "", meta, e
		}
		var raw []byte
		var statusErr error
		for _, ip := range ips {
			dest := net.JoinHostPort(ip.Unmap().String(), port)
			args := []string{"-q", "-sS", "-g", "-L", "--max-redirs", "0", "--noproxy", "*", "--proto", "=http,https", "--proto-redir", "=http,https", "--connect-to", "::" + dest, "--connect-timeout", "5", "--max-time", "18", "--compressed", "--include", "--max-filesize", strconv.Itoa(limit), "--user-agent", req.UA, "--config", "-"}
			child, cancel := context.WithCancel(ctx)
			cmd := exec.CommandContext(child, "curl", args...)
			// Keep the subscription token out of process listings.
			cmd.Stdin = strings.NewReader("url = " + strconv.Quote(u.String()) + "\n")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			pipe, err := cmd.StdoutPipe()
			if err != nil {
				cancel()
				return "", meta, err
			}
			if err = cmd.Start(); err != nil {
				cancel()
				if errors.Is(err, exec.ErrNotFound) {
					return "", meta, errors.New("缺少 curl，请安装 curl 和 ca-bundle 后重试")
				}
				return "", meta, fmt.Errorf("启动 curl 失败：%w", err)
			}
			raw, err = io.ReadAll(io.LimitReader(pipe, limit+65537))
			if err != nil || len(raw) > limit+65536 {
				cancel()
				cmd.Wait()
				return "", meta, errors.New("订阅响应读取失败或超过大小限制")
			}
			runErr := cmd.Wait()
			cancel()
			if runErr == nil {
				statusErr = nil
				break
			}
			if ex, ok := runErr.(*exec.ExitError); ok && ex.ExitCode() == 47 {
				statusErr = nil
				break
			}
			statusErr = fmt.Errorf("curl %v：%s", runErr, Summary(stderr.String()))
			if ex, ok := runErr.(*exec.ExitError); !ok || (ex.ExitCode() != 7 && ex.ExitCode() != 28) {
				break
			}
		}
		if ctx.Err() != nil {
			return "", meta, fmt.Errorf("订阅下载超时或中止：%w", ctx.Err())
		}
		if statusErr != nil {
			return "", meta, statusErr
		}
		reader := bufio.NewReader(bytes.NewReader(raw))
		var headers textproto.MIMEHeader
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return "", meta, errors.New("curl 未返回完整 HTTP 状态行")
			}
			parts := strings.Fields(line)
			if len(parts) < 2 || !strings.HasPrefix(parts[0], "HTTP/") {
				return "", meta, errors.New("订阅 HTTP 响应无效")
			}
			meta.Status, err = strconv.Atoi(parts[1])
			if err != nil {
				return "", meta, errors.New("无效 HTTP 状态码")
			}
			headers, err = textproto.NewReader(reader).ReadMIMEHeader()
			if err != nil {
				return "", meta, errors.New("订阅响应头无效")
			}
			if meta.Status >= 200 {
				break
			}
		}
		switch meta.Status {
		case 301, 302, 303, 307, 308:
			loc := headers.Get("Location")
			if loc == "" {
				return "", meta, fmt.Errorf("HTTP %d 缺少 Location", meta.Status)
			}
			u, e = u.Parse(loc)
			if e != nil {
				return "", meta, errors.New("订阅重定向无效")
			}
			continue
		}
		if meta.Status < 200 || meta.Status >= 300 {
			return "", meta, fmt.Errorf("订阅服务器返回 HTTP %d", meta.Status)
		}
		body, e := io.ReadAll(io.LimitReader(reader, limit+1))
		if e != nil {
			return "", meta, e
		}
		if len(body) > limit {
			return "", meta, errors.New("订阅正文超过 8 MiB")
		}
		if strings.Contains(strings.ToLower(headers.Get("Content-Type")), "text/html") || strings.HasPrefix(strings.TrimSpace(string(body)), "<") {
			return "", meta, fmt.Errorf("HTTP %d 返回 HTML：%s", meta.Status, Summary(string(body)))
		}
		meta.UserInfo = headers.Get("Subscription-Userinfo")
		return string(body), meta, nil
	}
	return "", meta, errors.New("订阅重定向超过 5 次")
}

// The private job directory carries large responses and keeps tokens out of ubus messages.
func Fetch(req Request) (string, Reply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := os.Stat("/etc/openwrt_release"); os.IsNotExist(err) {
		return download(ctx, req)
	}
	return fetchOpenWrt(ctx, req, jobRoot)
}

func fetchOpenWrt(ctx context.Context, req Request, root string) (string, Reply, error) {
	var meta Reply
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", meta, err
	}
	dir, e := os.MkdirTemp(root, "sub-")
	if e != nil {
		return "", meta, e
	}
	defer os.RemoveAll(dir)
	data, e := json.Marshal(req)
	if e != nil {
		return "", meta, e
	}
	if e = os.WriteFile(filepath.Join(dir, "request"), data, 0600); e != nil {
		return "", meta, e
	}
	arg, _ := json.Marshal(map[string]string{"job": filepath.Base(dir)})
	out, e := exec.CommandContext(ctx, "ubus", "-t", "21", "call", "luci.daestudio", Method, string(arg)).CombinedOutput()
	if e != nil {
		if ctx.Err() == nil {
			// Claim the same marker as RunJob so a late rpcd worker cannot
			// race the fallback into requesting the subscription twice.
			f, claimErr := os.OpenFile(filepath.Join(dir, "body"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if claimErr == nil {
				if err := f.Close(); err != nil {
					return "", meta, err
				}
				return download(ctx, req)
			}
		}
		return "", meta, fmt.Errorf("订阅 ubus 调用失败：%w %s", e, Summary(string(out)))
	}
	if e = json.Unmarshal(out, &meta); e != nil {
		return "", meta, errors.New("订阅 rpcd 响应格式无效")
	}
	if meta.Error != "" {
		return "", meta, errors.New(meta.Error)
	}
	body, e := os.ReadFile(filepath.Join(dir, "body"))
	return string(body), meta, e
}
func RunJob(job string) Reply {
	if !jobName.MatchString(job) {
		return Reply{Error: "无效的订阅任务标识"}
	}
	dir := filepath.Join(jobRoot, job)
	raw, e := os.ReadFile(filepath.Join(dir, "request"))
	if e != nil {
		return Reply{Error: "订阅任务不存在"}
	}
	f, e := os.OpenFile(filepath.Join(dir, "body"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return Reply{Error: "订阅任务已执行或不可写"}
	}
	var req Request
	var meta Reply
	if e = json.Unmarshal(raw, &req); e == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
		defer cancel()
		var body string
		body, meta, e = download(ctx, req)
		if e == nil {
			_, e = io.WriteString(f, body)
		}
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e != nil {
		meta.Error = e.Error()
	}
	return meta
}
