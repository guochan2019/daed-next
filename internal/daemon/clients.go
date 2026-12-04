package daemon

import (
	"bufio"
	"io"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ClientDevice struct {
	IP            string `json:"ip"`
	MAC           string `json:"mac"`
	Hostname      string `json:"hostname"`
	Interface     string `json:"interface"`
	Online        bool   `json:"online"`
	ActiveConns   int    `json:"activeConns"`
	UploadBps     int64  `json:"uploadBps"`
	DownloadBps   int64  `json:"downloadBps"`
	TotalUpload   int64  `json:"totalUpload"`
	TotalDownload int64  `json:"totalDownload"`
}

type clientTable map[netip.Addr]*ClientDevice

func (d clientTable) device(ip netip.Addr) *ClientDevice {
	if d[ip] == nil {
		d[ip] = &ClientDevice{IP: ip.String()}
	}
	return d[ip]
}

func clientMAC(raw string) string {
	m, err := net.ParseMAC(raw)
	if err != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" {
		return ""
	}
	return m.String()
}

func (d clientTable) leases(r io.Reader, now time.Time) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) < 4 {
			continue
		}
		expiry, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || expiry != 0 && expiry <= now.Unix() {
			continue
		}
		ip, err := netip.ParseAddr(f[2])
		mac := clientMAC(f[1])
		if err != nil || !ip.IsPrivate() || mac == "" {
			continue
		}
		dev := d.device(ip)
		dev.MAC = mac
		if f[3] != "*" {
			dev.Hostname = f[3]
		}
	}
}

func (d clientTable) arp(r io.Reader) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		f := strings.Fields(scanner.Text())
		if len(f) < 6 {
			continue
		}
		flags, err := strconv.ParseUint(f[2], 0, 32)
		if err != nil || flags&2 == 0 {
			continue
		}
		ip, err := netip.ParseAddr(f[0])
		mac := clientMAC(f[3])
		if err != nil || !ip.IsPrivate() || mac == "" {
			continue
		}
		dev := d.device(ip)
		if dev.MAC != mac {
			dev.Hostname = ""
		}
		dev.MAC, dev.Interface, dev.Online = mac, f[5], true
	}
}

type clientSample struct {
	at      time.Time
	devices clientTable
	flows   map[flowKey]flowBytes
	local   map[netip.Addr]bool
	warning string
}

func clientCounterDelta(current, previous uint64) int64 {
	if current < previous {
		return int64(current)
	}
	return int64(current - previous)
}

// Keep completed flows in device totals. A reused IP must not inherit another MAC's usage.
func (s *clientSample) scan(r io.Reader, prev clientSample) {
	s.flows = make(map[flowKey]flowBytes)
	scanner := bufio.NewScanner(r)
	counted, seen := false, false
	const maxLines = 65536
	lines := 0
	for lines < maxLines && scanner.Scan() {
		lines++
		line := scanner.Text()
		src, rest, ok := extractKVValue(line, "src=")
		if !ok {
			continue
		}
		ip, err := netip.ParseAddr(src)
		if err != nil || !ip.IsPrivate() || s.local[ip.Unmap()] {
			continue
		}
		dst, rest, ok := extractKVValue(rest, "dst=")
		if !ok {
			continue
		}
		target, err := netip.ParseAddr(dst)
		if err != nil || s.local[target.Unmap()] {
			continue
		}
		proto := uint8(6)
		if strings.Contains(line[:minInt(len(line), 40)], " udp ") {
			proto = 17
		} else if !strings.Contains(line[:minInt(len(line), 40)], " tcp ") {
			continue
		}
		sport, rest, ok := extractKVValue(rest, "sport=")
		if !ok {
			continue
		}
		dport, rest, ok := extractKVValue(rest, "dport=")
		if !ok {
			continue
		}
		sp, ok1 := parseUint16Fast(sport)
		dp, ok2 := parseUint16Fast(dport)
		if !ok1 || !ok2 {
			continue
		}
		key := flowKey{proto, ip, target, sp, dp}
		if _, duplicate := s.flows[key]; duplicate {
			continue
		}
		s.flows[key] = prev.flows[key]
		seen = true
		dev := s.devices.device(ip)
		if proto == 6 && strings.Contains(line, "ESTABLISHED") || proto == 17 && !strings.Contains(line, "[UNREPLIED]") {
			dev.ActiveConns++
			dev.Online = true
		}
		up, rest, ok := extractKVValue(rest, "bytes=")
		if !ok {
			continue
		}
		down, _, ok := extractKVValue(rest, "bytes=")
		if !ok {
			continue
		}
		tx, ok1 := parseUint64Fast(up)
		rx, ok2 := parseUint64Fast(down)
		if !ok1 || !ok2 {
			continue
		}
		counted = true
		s.flows[key] = flowBytes{tx, rx}
		old := prev.flows[key]
		if last := prev.devices[ip]; last != nil && last.MAC != "" && dev.MAC != "" && last.MAC != dev.MAC {
			old = flowBytes{}
		}
		dev.TotalUpload += clientCounterDelta(tx, old.tx)
		dev.TotalDownload += clientCounterDelta(rx, old.rx)
	}
	if lines == maxLines || scanner.Err() != nil {
		for key, old := range prev.flows {
			if _, seen := s.flows[key]; !seen && !s.local[key.origSrc.Unmap()] && !s.local[key.origDst.Unmap()] {
				s.flows[key] = old
				s.devices.device(key.origSrc)
			}
		}
		s.warning = "连接表达到 65536 行采样上限，部分连接未统计"
	}
	if scanner.Err() != nil {
		s.warning = "连接表读取中断，统计可能不完整"
	} else if seen && !counted {
		s.warning = "连接表没有字节计数，流量和速率暂不可用"
	}
	elapsed := s.at.Sub(prev.at).Seconds()
	for ip, dev := range s.devices {
		last := prev.devices[ip]
		if last != nil && last.MAC != "" && dev.MAC != "" && last.MAC != dev.MAC {
			continue
		}
		if !prev.at.IsZero() && elapsed > 0 && elapsed <= 10 {
			dev.UploadBps = int64(float64(dev.TotalUpload) / elapsed)
			dev.DownloadBps = int64(float64(dev.TotalDownload) / elapsed)
		}
		if last != nil {
			dev.TotalUpload += last.TotalUpload
			dev.TotalDownload += last.TotalDownload
		}
	}
}

type clientTracker struct {
	mu       sync.Mutex
	pending  chan struct{}
	last     clientSample
	list     []ClientDevice
	cachedAt time.Time
}

func sampleClients(prev clientSample) clientSample {
	s := clientSample{at: time.Now(), devices: make(clientTable), local: make(map[netip.Addr]bool)}
	addrs, addrErr := net.InterfaceAddrs()
	for _, a := range addrs {
		if prefix, err := netip.ParsePrefix(a.String()); err == nil {
			s.local[prefix.Addr().Unmap()] = true
		}
	}
	for _, path := range []string{"/tmp/dhcp.leases", "/var/lib/misc/dnsmasq.leases"} {
		if f, err := os.Open(path); err == nil {
			s.devices.leases(f, s.at)
			f.Close()
			break
		}
	}
	if f, err := os.Open("/proc/net/arp"); err == nil {
		s.devices.arp(f)
		f.Close()
	}
	for ip := range s.local {
		delete(s.devices, ip)
	}
	if f, err := os.Open("/proc/net/nf_conntrack"); err == nil {
		s.scan(f, prev)
		f.Close()
	} else {
		s.warning = "无法读取 nf_conntrack，仅显示 DHCP 和 ARP 设备信息"
		s.flows = prev.flows
		for ip, d := range s.devices {
			if old := prev.devices[ip]; old != nil && old.MAC == d.MAC {
				d.TotalUpload, d.TotalDownload = old.TotalUpload, old.TotalDownload
			}
		}
	}
	if addrErr != nil {
		s.warning = strings.TrimSpace(s.warning + " 无法读取本机地址，统计可能包含路由器流量")
	}
	return s
}

// Clients shares one immutable snapshot across simultaneous dashboard requests.
func (m *Manager) Clients() ([]ClientDevice, string) {
	if m.mockMode || runtime.GOOS != "linux" {
		return []ClientDevice{
			{"192.168.1.12", "02:11:22:33:44:12", "MacBook Pro", "br-lan", true, 34, 24576, 1824000, 36500000, 430000000},
			{"192.168.1.18", "02:11:22:33:44:18", "iPhone", "br-lan", true, 12, 7800, 153000, 9760000, 81000000},
			{"192.168.1.32", "02:11:22:33:44:32", "Apple TV", "br-lan", true, 8, 13400, 3820000, 21500000, 5080000000},
			{"192.168.1.80", "02:11:22:33:44:80", "NAS", "", false, 0, 0, 0, 0, 0},
		}, "模拟设备数据"
	}
	m.traffic.ensureConntrackAcct()
	return m.clients.snapshot(sampleClients)
}

func (t *clientTracker) snapshot(collect func(clientSample) clientSample) ([]ClientDevice, string) {
	t.mu.Lock()
	for t.pending != nil {
		done := t.pending
		t.mu.Unlock()
		<-done
		t.mu.Lock()
	}
	if time.Since(t.cachedAt) < time.Second {
		list, warning := t.list, t.last.warning
		t.mu.Unlock()
		return list, warning
	}
	t.pending = make(chan struct{})
	prev := t.last
	t.mu.Unlock()

	next := collect(prev)
	list := make([]ClientDevice, 0, len(next.devices))
	for _, d := range next.devices {
		list = append(list, *d)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].IP < list[j].IP })

	t.mu.Lock()
	t.last, t.list, t.cachedAt = next, list, time.Now()
	close(t.pending)
	t.pending = nil
	t.mu.Unlock()
	return list, next.warning
}
