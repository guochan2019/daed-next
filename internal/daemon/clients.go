package daemon

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ClientDevice struct {
	Routed        bool               `json:"routed"`
	IP            string             `json:"ip"`
	MAC           string             `json:"mac"`
	Hostname      string             `json:"hostname"`
	Interface     string             `json:"interface"`
	Online        bool               `json:"online"`
	ActiveConns   int                `json:"activeConns"`
	UploadBps     int64              `json:"uploadBps"`
	DownloadBps   int64              `json:"downloadBps"`
	TotalUpload   int64              `json:"totalUpload"`
	TotalDownload int64              `json:"totalDownload"`
	Routes        []ClientRouteStat  `json:"routes,omitempty"`
	RecentConns   []ClientRecentConn `json:"recentConns,omitempty"`
}

func (d ClientDevice) hasRoutedTraffic() bool {
	return d.ActiveConns > 0 || d.TotalUpload > 0 || d.TotalDownload > 0 || len(d.Routes) > 0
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

type ipv6Neighbor struct {
	mac, iface string
	online     bool
}

type clientSample struct {
	ipv6Neigh   map[netip.Addr]ipv6Neighbor
	prefixes    []netip.Prefix
	owners      map[netip.Addr]netip.Addr
	primaryMAC  map[string]netip.Addr
	at          time.Time
	devices     clientTable
	flows       map[flowKey]flowBytes
	nativeFlows map[string]flowBytes
	local       map[netip.Addr]bool
	warning     string
	telemetry   string
}

func lanInterface(name, wan string, configured []string) bool {
	if name == "" || name == "lo" {
		return false
	}
	if len(configured) != 0 {
		return slices.Contains(configured, name)
	}
	if name == wan || strings.HasPrefix(name, "wan") || strings.HasPrefix(name, "ppp") || strings.HasPrefix(name, "wg") {
		return false
	}
	return strings.HasPrefix(name, "br-lan") || !isVirtualOrBridgeIface(name)
}

func (s *clientSample) readNeighbors(r io.Reader, wan string, lan []string) {
	s.ipv6Neigh = make(map[netip.Addr]ipv6Neighbor)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || slices.Contains(fields, "FAILED") || slices.Contains(fields, "INCOMPLETE") {
			continue
		}
		ip, err := netip.ParseAddr(fields[0])
		if err != nil || !ip.Is6() || ip.Is4In6() || !ip.IsGlobalUnicast() || ip.Zone() != "" || s.local[ip] {
			continue
		}
		dev, addr := slices.Index(fields, "dev"), slices.Index(fields, "lladdr")
		if dev < 0 || addr < 0 || dev+1 >= len(fields) || addr+1 >= len(fields) || !lanInterface(fields[dev+1], wan, lan) {
			continue
		}
		if mac := clientMAC(fields[addr+1]); mac != "" {
			s.ipv6Neigh[ip] = ipv6Neighbor{mac, fields[dev+1], !slices.Contains(fields, "STALE")}
		}
	}
}

func (s *clientSample) isLanClientIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.Zone() != "" || s.local[ip] {
		return false
	}
	if ip.IsPrivate() {
		return true
	}
	if !ip.Is6() {
		return false
	}
	if _, ok := s.ipv6Neigh[ip]; ok {
		return true
	}
	for _, p := range s.prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Select one stable row per MAC, preferring a live IPv4 address over a lease.
func (s *clientSample) indexNeighbors() {
	byMAC := make(map[string]netip.Addr)
	for ip, n := range s.ipv6Neigh {
		d := s.devices.device(ip)
		d.MAC, d.Interface, d.Online = n.mac, n.iface, n.online
	}
	for ip, d := range s.devices {
		if d.MAC == "" {
			continue
		}
		old, ok := byMAC[d.MAC]
		if !ok || ip.Is4() && !old.Is4() || ip.Is4() == old.Is4() && (d.Online && !s.devices[old].Online || d.Online == s.devices[old].Online && ip.Less(old)) {
			byMAC[d.MAC] = ip
		}
	}
	s.primaryMAC = byMAC
	s.owners = make(map[netip.Addr]netip.Addr)
	for ip, n := range s.ipv6Neigh {
		primary := byMAC[n.mac]
		if primary == ip {
			continue
		}
		s.owners[ip] = primary
		d := s.devices[primary]
		d.Online = d.Online || n.online
		if d.Interface == "" {
			d.Interface = n.iface
		}
		delete(s.devices, ip)
	}
}

func (s *clientSample) owner(ip netip.Addr) netip.Addr {
	if primary, ok := s.owners[ip]; ok {
		return primary
	}
	return ip
}

// Keep the original tuple as the flow key, even when the client is the responder.
func (s *clientSample) flowClient(src, dst netip.Addr) (netip.Addr, bool) {
	if s.local[src] || s.local[dst] || !src.IsGlobalUnicast() || !dst.IsGlobalUnicast() {
		return netip.Addr{}, false
	}
	out, in := s.isLanClientIP(src), s.isLanClientIP(dst)
	if out == in {
		return netip.Addr{}, false
	}
	if in {
		return dst, true
	}
	return src, false
}

func clientCounterDelta(current, previous uint64) int64 {
	if current < previous {
		return int64(current)
	}
	return int64(current - previous)
}

// Keep completed flows in device totals. A reused IP must not inherit another MAC's usage.
func (s *clientSample) scan(r io.Reader, prev clientSample) {
	s.indexNeighbors()
	offloaded := false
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
		if err != nil {
			continue
		}
		dst, rest, ok := extractKVValue(rest, "dst=")
		if !ok {
			continue
		}
		target, err := netip.ParseAddr(dst)
		ip, target = ip.Unmap(), target.Unmap()
		client, inbound := s.flowClient(ip, target)
		if err != nil || !client.IsValid() {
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
		if strings.Contains(line, "[OFFLOAD]") || strings.Contains(line, "[HW_OFFLOAD]") {
			offloaded = true
		}
		key := flowKey{proto, ip, target, sp, dp}
		if _, duplicate := s.flows[key]; duplicate {
			continue
		}
		s.flows[key] = prev.flows[key]
		seen = true
		dev := s.devices.device(s.owner(client))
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
		if inbound {
			tx, rx = rx, tx
		}
		counted = true
		s.flows[key] = flowBytes{tx, rx}
		old := prev.flows[key]
		if last := prev.devices[prev.owner(client)]; last != nil && last.MAC != "" && dev.MAC != "" && last.MAC != dev.MAC {
			old = flowBytes{}
		}
		dev.TotalUpload += clientCounterDelta(tx, old.tx)
		dev.TotalDownload += clientCounterDelta(rx, old.rx)
	}
	if lines == maxLines || scanner.Err() != nil {
		for key, old := range prev.flows {
			// Keep the newest sample first. Repeated truncated scans must
			// not accumulate stale flows beyond the scanner's own limit.
			if len(s.flows) >= maxLines {
				break
			}
			client, _ := s.flowClient(key.origSrc, key.origDst)
			if _, seen := s.flows[key]; !seen && client.IsValid() {
				s.flows[key] = old
				s.devices.device(s.owner(client))
			}
		}
		s.warning = "连接表达到 65536 行采样上限，部分连接未统计"
	}
	if scanner.Err() != nil {
		s.warning = "连接表读取中断，统计可能不完整"
	} else if seen && !counted && s.warning == "" {
		s.warning = "连接表没有字节计数，流量和速率暂不可用"
	}
	if offloaded {
		s.warning = strings.TrimSpace(s.warning + " 检测到部分连接处于防火墙流量分载 ([OFFLOAD])，终端速率可能低于 WAN 实际速率；如需完整统计与 eBPF 分流，请在 OpenWrt 防火墙关闭软件/硬件加速")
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
	}
	s.carryTotals(prev)
}

func (s *clientSample) carryTotals(prev clientSample) {
	// A merged row can have many addresses. Transfer each previous total exactly once.
	for ip, last := range prev.devices {
		d := s.devices[s.owner(ip)]
		if primary, ok := s.primaryMAC[last.MAC]; ok && (d == nil || d.MAC != last.MAC) {
			d = s.devices[primary]
		}
		if d != nil && (last.MAC == "" || d.MAC == "" || d.MAC == last.MAC) {
			d.TotalUpload += last.TotalUpload
			d.TotalDownload += last.TotalDownload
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

func clientInventory(lan []string) (clientSample, error) {
	s := clientSample{at: time.Now(), devices: make(clientTable), local: make(map[netip.Addr]bool)}
	wan := detectDefaultRouteIface()
	interfaces, addrErr := net.Interfaces()
	for _, iface := range interfaces {
		addrs, err := iface.Addrs()
		if err != nil {
			addrErr = err
			continue
		}
		for _, a := range addrs {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := prefix.Addr().Unmap()
			s.local[ip] = true
			if ip.Is6() && ip.IsGlobalUnicast() && prefix.Bits() > 0 && lanInterface(iface.Name, wan, lan) {
				s.prefixes = append(s.prefixes, prefix.Masked())
			}
		}
	}
	if path, err := exec.LookPath("ip"); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "-6", "neigh", "show")
		cmd.WaitDelay = 100 * time.Millisecond
		if data, err := cmd.Output(); err == nil {
			s.readNeighbors(bytes.NewReader(data), wan, lan)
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
	for ip, d := range s.devices {
		if d.Interface != "" && !lanInterface(d.Interface, wan, lan) {
			delete(s.devices, ip)
		}
	}
	return s, addrErr
}

func sampleClients(prev clientSample, lan []string) clientSample {
	s, addrErr := clientInventory(lan)
	if f, err := os.Open("/proc/net/nf_conntrack"); err == nil {
		s.scan(f, prev)
		f.Close()
	} else {
		s.warning = "仅显示 DHCP 和 ARP 设备信息"
		s.flows = prev.flows
		s.indexNeighbors()
		// Preserve totals from the previous sample, then add the delta of the
		// live native-API flows. If the API is unavailable, the totals remain
		// exactly as before.
		s.carryTotals(prev)
		elapsed := 0.0
		if !prev.at.IsZero() {
			elapsed = s.at.Sub(prev.at).Seconds()
			if elapsed <= 0 || elapsed > 60 {
				elapsed = 0
			}
		}
		if applyNativeStats(&s, prev.nativeFlows, elapsed) {
			s.warning = "代理流量统计来自 dae native API，直连流量仅有路由信息"
		}
	}
	if addrErr != nil {
		s.warning = strings.TrimSpace(s.warning + " 无法读取本机地址，统计可能包含路由器流量")
	}
	return s
}

// Clients shares one immutable snapshot across simultaneous dashboard requests.
func (m *Manager) Clients(level string, aliases map[string]string, lan []string) ([]ClientDevice, string, string) {
	enabled := level == "debug" || level == "trace"
	if m.mockMode || runtime.GOOS != "linux" {
		devices := []ClientDevice{
			{IP: "192.168.1.12", MAC: "02:11:22:33:44:12", Hostname: "MacBook Pro", Interface: "br-lan", Online: true, ActiveConns: 34, UploadBps: 24576, DownloadBps: 1824000, TotalUpload: 36500000, TotalDownload: 430000000},
			{IP: "192.168.1.18", MAC: "02:11:22:33:44:18", Hostname: "iPhone", Interface: "br-lan", Online: true, ActiveConns: 12, UploadBps: 7800, DownloadBps: 153000, TotalUpload: 9760000, TotalDownload: 81000000},
			{IP: "192.168.1.32", MAC: "02:11:22:33:44:32", Hostname: "Apple TV", Interface: "br-lan", Online: true, ActiveConns: 8, UploadBps: 13400, DownloadBps: 3820000, TotalUpload: 21500000, TotalDownload: 5080000000},
			{IP: "192.168.1.80", MAC: "02:11:22:33:44:80", Hostname: "NAS", Interface: "br-lan", Online: true},
		}
		for i := range devices {
			devices[i].Routed = devices[i].hasRoutedTraffic()
		}
		if !enabled {
			return devices, "模拟设备数据", "log_level_too_low"
		}
		mockRoutes(devices)
		return devices, "模拟设备及连接数据", "mock"
	}
	m.traffic.ensureConntrackAcct()
	list, warning, status := m.clients.snapshot(func(prev clientSample) clientSample {
		sample := sampleClients(prev, lan)
		sample.telemetry = "log_level_too_low"
		if enabled {
			sample.telemetry = "no_log"
			if path, system, err := activeCoreLog(); err == nil && !system {
				sample.telemetry = sample.readRoutes(path)
			}
		}
		return sample
	})
	// Cached samples are immutable. Apply the current aliases to a response copy.
	devices := append([]ClientDevice{}, list...)
	for i := range devices {
		d := &devices[i]
		if enabled {
			d.Routes = append([]ClientRouteStat(nil), d.Routes...)
			d.RecentConns = append([]ClientRecentConn(nil), d.RecentConns...)
			d.resolveAliases(aliases)
		} else {
			d.Routes, d.RecentConns = nil, nil
		}
		d.Routed = d.hasRoutedTraffic()
	}
	if !enabled {
		status = "log_level_too_low"
	} else if status == "log_level_too_low" {
		status = "waiting"
	}
	return devices, warning, status
}

func (t *clientTracker) snapshot(collect func(clientSample) clientSample) ([]ClientDevice, string, string) {
	t.mu.Lock()
	for t.pending != nil {
		done := t.pending
		t.mu.Unlock()
		<-done
		t.mu.Lock()
	}
	if time.Since(t.cachedAt) < time.Second {
		list, warning, status := t.list, t.last.warning, t.last.telemetry
		t.mu.Unlock()
		return list, warning, status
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
	return list, next.warning, next.telemetry
}
