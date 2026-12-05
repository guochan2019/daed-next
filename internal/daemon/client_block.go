package daemon

import (
	"bytes"
	"context"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Resolve MACs before grouping addresses into display rows. A current neighbor
// entry takes precedence over a lease when an address has changed hands.
func (s *clientSample) blockedIPs(keys map[string]bool) []netip.Addr {
	unique := map[netip.Addr]bool{}
	for key := range keys {
		if text, ok := strings.CutPrefix(key, "ip:"); ok {
			if ip, err := netip.ParseAddr(text); err == nil && s.isLanClientIP(ip) {
				unique[ip.Unmap()] = true
			}
		}
	}
	for ip, d := range s.devices {
		if _, known := s.ipv6Neigh[ip]; !known && d.MAC != "" && keys["mac:"+d.MAC] && s.isLanClientIP(ip) {
			unique[ip] = true
		}
	}
	for ip, n := range s.ipv6Neigh {
		if keys["mac:"+n.mac] && s.isLanClientIP(ip) {
			unique[ip] = true
		}
	}
	list := make([]netip.Addr, 0, len(unique))
	for ip := range unique {
		list = append(list, ip)
	}
	slices.SortFunc(list, netip.Addr.Compare)
	return list
}

func conntrackDeleteArgs(ip netip.Addr, direction string) []string {
	args := []string{"-D", direction, ip.String()}
	if ip.Is6() {
		args = append(args, "-f", "ipv6")
	}
	return args
}

var deletedFlows = regexp.MustCompile(`(?m): ([0-9]+) flow entries have been deleted\.?\s*$`)

func deleteClientFlows(ctx context.Context, tool string, args []string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.WaitDelay = 150 * time.Millisecond
	var summary bytes.Buffer
	cmd.Stderr = &summary // Discard the potentially large per-flow dump on stdout.
	err := cmd.Run()
	match := deletedFlows.FindStringSubmatch(summary.String())
	if match != nil && ctx.Err() == nil {
		n, parseErr := strconv.Atoi(match[1])
		if parseErr == nil && (err == nil || n == 0 && cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 1) {
			return n, nil
		}
	}
	if err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("未能确认 conntrack 清理结果")
}

func (m *Manager) DropBlockedClientConns(keys map[string]bool, lan []string) string {
	if m.mockMode || runtime.GOOS != "linux" || len(keys) == 0 {
		return ""
	}
	path, err := exec.LookPath("conntrack")
	if err != nil {
		return "已应用禁止联网（系统未安装 conntrack，该设备已建立的长连接需重连 Wi-Fi 或等待超时后断开）"
	}
	s, err := clientInventory(lan)
	if err != nil || len(s.local) == 0 {
		return "已应用禁止联网；无法核实路由器本机地址，已跳过连接清理"
	}
	ips := s.blockedIPs(keys)
	if len(ips) == 0 {
		return "已应用禁止联网；尚未找到目标设备的局域网地址，已跳过连接清理"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	total, failed := 0, false
	for _, ip := range ips {
		for _, direction := range []string{"-s", "-d"} {
			n, err := deleteClientFlows(ctx, path, conntrackDeleteArgs(ip, direction))
			total += n
			if err != nil {
				failed = true
			}
			if ctx.Err() != nil {
				break
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	if failed {
		return fmt.Sprintf("已应用禁止联网；已确认清理 %d 条连接，部分清理未完成，请重连或等待超时", total)
	}
	if total == 0 {
		return "已应用禁止联网；未发现该设备的既有连接记录"
	}
	return fmt.Sprintf("已应用禁止联网并清理该设备的既有连接（%d 条）", total)
}
