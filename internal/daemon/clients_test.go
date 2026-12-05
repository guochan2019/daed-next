package daemon

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientLeases(t *testing.T) {
	devices := make(clientTable)
	devices.leases(strings.NewReader(`200 02:11:22:33:44:55 192.168.1.3 phone *
0 02:11:22:33:44:56 192.168.1.4 * *
99 02:11:22:33:44:57 192.168.1.5 expired *
200 invalid 192.168.1.6 broken *
bad`), time.Unix(100, 0))
	d := devices[netip.MustParseAddr("192.168.1.3")]
	if len(devices) != 2 || d == nil || d.Hostname != "phone" || d.MAC != "02:11:22:33:44:55" || d.Online || devices[netip.MustParseAddr("192.168.1.4")].Hostname != "" {
		t.Fatalf("leases: %+v", d)
	}
}

func TestClientARP(t *testing.T) {
	devices := make(clientTable)
	devices.arp(strings.NewReader(`IP address HW type Flags HW address Mask Device
10.0.0.2 0x1 0x2 02:AA:22:33:44:55 * br-lan
10.0.0.3 0x1 0x0 02:11:22:33:44:55 * br-lan
10.0.0.4 0x1 0x2 00:00:00:00:00:00 * br-lan
8.8.8.8 0x1 0x2 02:11:22:33:44:55 * eth0`))
	d := devices[netip.MustParseAddr("10.0.0.2")]
	if len(devices) != 1 || d == nil || !d.Online || d.Interface != "br-lan" || d.MAC != "02:aa:22:33:44:55" {
		t.Fatalf("arp: %+v", d)
	}
}

func TestClientConntrack(t *testing.T) {
	ip := netip.MustParseAddr("10.0.0.2")
	tcp := "ipv4 2 tcp 6 50 ESTABLISHED src=10.0.0.2 dst=1.1.1.1 sport=5001 dport=443 packets=2 bytes=100 src=1.1.1.1 dst=10.0.0.2 sport=443 dport=5001 packets=4 bytes=200\n"
	udp := "ipv4 2 udp 17 20 src=10.0.0.2 dst=1.1.1.1 sport=5002 dport=53 bytes=20 src=1.1.1.1 dst=10.0.0.2 sport=53 dport=5002 bytes=70\n"
	first := clientSample{at: time.Now(), devices: make(clientTable)}
	first.scan(strings.NewReader(tcp+udp+strings.Replace(tcp, "10.0.0.2", "8.8.8.8", 1)), clientSample{})
	d := first.devices[ip]
	if len(first.devices) != 1 || d == nil || d.ActiveConns != 2 || d.TotalUpload != 120 || d.TotalDownload != 270 || d.DownloadBps != 0 {
		t.Fatalf("first: %+v", d)
	}
	next := clientSample{at: first.at.Add(2 * time.Second), devices: make(clientTable)}
	next.scan(strings.NewReader(strings.NewReplacer("bytes=100", "bytes=180", "bytes=200", "bytes=500").Replace(tcp)), first)
	d = next.devices[ip]
	if d.ActiveConns != 1 || d.UploadBps != 40 || d.DownloadBps != 150 || d.TotalUpload != 200 || d.TotalDownload != 570 {
		t.Fatalf("next: %+v", d)
	}
	missing := clientSample{at: next.at.Add(time.Second), devices: make(clientTable)}
	missing.scan(strings.NewReader(strings.ReplaceAll(tcp, "bytes=", "ignored=")), next)
	if missing.devices[ip].ActiveConns != 1 || missing.warning == "" {
		t.Fatal("missing counters lost connection information")
	}
}

func TestClientSnapshotSharesScan(t *testing.T) {
	var tracker clientTracker
	var calls atomic.Int32
	var wg sync.WaitGroup
	collect := func(prev clientSample) clientSample {
		calls.Add(1)

		devices := make(clientTable)
		devices.device(netip.MustParseAddr("10.0.0.2"))
		return clientSample{devices: devices, at: time.Now().Add(-2 * time.Second)}
	}
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, _, _ := tracker.snapshot(collect)
			if len(list) != 1 {
				t.Error("expected one shared client")
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("got %d scans", calls.Load())
	}
}

func TestClientLocalFilteringDedupAndResume(t *testing.T) {
	const flow = "ipv4 2 tcp 6 200 ESTABLISHED src=192.168.1.3 dst=1.1.1.1 sport=48123 dport=443 bytes=100 src=1.1.1.1 dst=192.168.1.3 sport=443 dport=48123 bytes=400\n"
	ip := netip.MustParseAddr("192.168.1.3")
	local := map[netip.Addr]bool{netip.MustParseAddr("192.168.1.1"): true, netip.MustParseAddr("172.17.0.1"): true}
	sample := func(prev clientSample, delay time.Duration, lines string) clientSample {
		s := clientSample{at: prev.at.Add(delay), local: local, devices: make(clientTable)}
		s.scan(strings.NewReader(lines), prev)
		return s
	}
	first := sample(clientSample{}, time.Second, flow+flow+strings.Replace(flow, "src=192.168.1.3", "src=172.17.0.1", 1)+strings.Replace(flow, "dst=1.1.1.1", "dst=192.168.1.1", 1))
	d := first.devices[ip]
	if len(first.devices) != 1 || len(first.flows) != 1 || d == nil || d.ActiveConns != 1 || d.TotalUpload != 100 || d.TotalDownload != 400 || d.DownloadBps != 0 {
		t.Fatalf("first %+v", d)
	}
	cut := sample(first, 2*time.Second, strings.Repeat("ignored\n", 65536)+flow)
	if len(cut.flows) != 1 || cut.warning == "" {
		t.Fatal("lost previous counters at cutoff")
	}
	after := sample(cut, 2*time.Second, flow)
	if d = after.devices[ip]; d.TotalDownload != 400 || d.DownloadBps != 0 {
		t.Fatalf("double count: %+v", d)
	}
	resume := sample(after, 11*time.Second, strings.Replace(flow, "bytes=400", "bytes=90000", 1))
	if resume.devices[ip].DownloadBps != 0 {
		t.Fatal("stale rate after idle interval")
	}
	fresh := sample(resume, 2*time.Second, strings.Replace(flow, "bytes=400", "bytes=90200", 1))
	if fresh.devices[ip].DownloadBps != 100 {
		t.Fatal("incorrect baseline after resume")
	}
}

func TestClientRouteLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dae.log")
	ip := netip.MustParseAddr("192.168.1.12")
	ip6 := netip.MustParseAddr("fd00::9")
	sample := clientSample{devices: make(clientTable), local: map[netip.Addr]bool{netip.MustParseAddr("203.0.113.42"): true}}
	d := sample.devices.device(ip)
	d.MAC = "02:11:22:33:44:12"
	other := sample.devices.device(ip6)
	const log = `time="2026-12-04 15:00:00" level=info msg="192.168.1.12:51234 <-> www.google.com:443" dialer=hk_iepl_01 dscp=0 mac="02:11:22:33:44:12" network=tcp4 outbound=proxy
time=15:00:02 level=debug msg="[fd00::9]:5081 <-> [2606:4700:4700::1111]:443" mac="02:11:22:33:44:12" dialer="node name" network="tcp6" outbound="streaming"
time=15:00:03 level=info msg="[2001:db8::8]:5012 <-> example.org:443" dialer=hk_iepl_01 network=tcp6 mac=02:11:22:33:44:12 outbound=proxy
time=15:00:04 msg="192.168.1.12:5019 <-> 1.1.1.1:53" network="udp4(DNS)" outbound=proxy
time=15:00:05 msg="192.168.1.12:5019 <-> 8.8.8.8:53" network=udp4 _qname=test outbound=direct
time=15:00:06 msg="192.168.1.12:5020 <-> 203.0.113.42:2023" outbound=direct
time=15:00:06 msg="192.168.1.12:5020 <-> router.example.com:2023" ip="203.0.113.42:2023" outbound=direct
[2026-12-04 15:00:07] DEBUG 192.168.1.12:51205 <-> example.net:443 dialer=hk_iepl_01 outbound=proxy network=tcp4
 time=15:00:07 msg="192.168.1.12:5011 <-> 192.168.2.2:80" outbound=direct
`
	if err := os.WriteFile(path, []byte(strings.Replace(log, "outbound=proxy", "outbound=\x1b[31mproxy\x1b[0m", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if sample.readRoutes(path) != "active" {
		t.Fatal("no routes")
	}
	d.resolveAliases(map[string]string{"hk_iepl_01": "香港专线"})
	if len(d.Routes) != 1 || d.Routes[0].Hits != 3 || d.Routes[0].DialerName != "香港专线" || d.Routes[0].LastSeen != "2026-12-04 15:00:07" || len(d.RecentConns) != 3 || d.RecentConns[0].Target != "example.net:443" || d.RecentConns[1].Target != "example.org:443" || d.RecentConns[2].Time != "2026-12-04 15:00:00" || d.RecentConns[1].DialerName != "香港专线" {
		t.Fatalf("%+v", d)
	}
	if len(other.RecentConns) != 1 || other.RecentConns[0].Network != "tcp6" || other.RecentConns[0].Dialer != "node name" || other.RecentConns[0].Outbound != "streaming" {
		t.Fatalf("%+v", other)
	}
}

func TestClientRouteWindowAndMissingLog(t *testing.T) {
	s := clientSample{devices: make(clientTable)}
	d := s.devices.device(netip.MustParseAddr("10.0.0.3"))
	path := filepath.Join(t.TempDir(), "dae.log")
	if s.readRoutes(path) != "no_log" || s.readRoutes(t.TempDir()) != "no_log" {
		t.Fatal("missing or unreadable log")
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if s.readRoutes(path) != "waiting" {
		t.Fatal("empty log")
	}
	line := "level=info msg=\"10.0.0.3:1144 <-> example.org:443\" outbound=direct\n"
	suffix := strings.Repeat(line, 42)
	truncated := strings.TrimSuffix(line, "\n")
	data := line + strings.Repeat("x", 50) + truncated + strings.Repeat(" ", clientLogWindow-len(suffix)-len(truncated)-1) + "\n" + suffix
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if s.readRoutes(path) != "active" || len(d.RecentConns) != 30 || len(d.Routes) != 1 || d.Routes[0].Hits != 42 {
		t.Fatalf("%+v", d)
	}
}

func TestClientRoutedSignalsAndExitLimit(t *testing.T) {
	if (ClientDevice{Online: true, Interface: "br-lan"}).hasRoutedTraffic() {
		t.Fatal("ARP alone marked as routed")
	}
	for _, d := range []ClientDevice{{ActiveConns: 1}, {TotalUpload: 1}, {TotalDownload: 1}, {Routes: []ClientRouteStat{{}}}} {
		if !d.hasRoutedTraffic() {
			t.Fatal(d)
		}
	}
	var d ClientDevice
	for _, tag := range strings.Fields("a b c d e f g h i a") {
		d.record(ClientRecentConn{Outbound: "proxy", Dialer: tag})
	}
	if len(d.Routes) != 8 || d.Routes[0].Hits != 2 || len(d.RecentConns) != 10 {
		t.Fatal(d)
	}
}

func TestClientIPv6NeighborScope(t *testing.T) {
	addr := netip.MustParseAddr
	const mac = "02:11:22:33:44:55"
	s := clientSample{local: map[netip.Addr]bool{addr("240e::1"): true}}
	rows := `240e::2 dev br-lan lladdr 02:11:22:33:44:55 REACHABLE
240e::3 dev br-lan lladdr 02:11:22:33:44:55 FAILED
240e::4 dev br-lan INCOMPLETE
240e::5 dev br-lan lladdr 01:11:22:33:44:55 REACHABLE
240e::6 dev eth1 lladdr 02:11:22:33:44:55 REACHABLE
240e::1 dev br-lan lladdr 02:11:22:33:44:55 REACHABLE
fe80::1 dev br-lan lladdr 02:11:22:33:44:55 STALE
ff02::1 dev br-lan lladdr 02:11:22:33:44:55 REACHABLE
::1 dev br-lan lladdr 02:11:22:33:44:55 REACHABLE
240e::7 dev docker0 lladdr 02:11:22:33:44:55 REACHABLE`
	s.readNeighbors(strings.NewReader(rows), "eth1", nil)
	if len(s.ipv6Neigh) != 1 || s.ipv6Neigh[addr("240e::2")] != (ipv6Neighbor{mac, "br-lan", true}) {
		t.Fatalf("neighbors: %v", s.ipv6Neigh)
	}
	s.readNeighbors(strings.NewReader(rows), "eth1", []string{"eth1"})
	if len(s.ipv6Neigh) != 1 || s.ipv6Neigh[addr("240e::6")].iface != "eth1" {
		t.Fatalf("explicit interfaces: %v", s.ipv6Neigh)
	}
}

func TestClientIPv6DirectionalAccounting(t *testing.T) {
	addr := netip.MustParseAddr
	v4, v6, local := addr("192.168.1.9"), addr("2409:123::9"), addr("2409:123::1")
	const mac = "02:11:22:33:44:55"
	makeSample := func(v4Known bool, prev clientSample, data string) clientSample {
		s := clientSample{at: prev.at.Add(time.Second), devices: make(clientTable), local: map[netip.Addr]bool{local: true},
			prefixes: []netip.Prefix{netip.MustParsePrefix("2409:123::/64")}, ipv6Neigh: map[netip.Addr]ipv6Neighbor{v6: {mac, "br-lan", true}}}
		if v4Known {
			s.devices.device(v4).MAC = mac
		}
		s.scan(strings.NewReader(data), prev)
		return s
	}
	flow := func(src, dst string, a, b int) string {
		return fmt.Sprintf("ipv6 10 tcp 6 90 ESTABLISHED src=%s dst=%s sport=30001 dport=443 bytes=%d src=%s dst=%s sport=443 dport=30001 bytes=%d [HW_OFFLOAD]\n", src, dst, a, dst, src, b)
	}
	remote := "2606:4700:4700::1111"
	a := flow(v6.String(), remote, 100, 900)
	b := flow(remote, v6.String(), 150, 700)
	noise := flow(v6.String(), local.String(), 99, 99) + flow("2409:123::15", v6.String(), 99, 99) + flow(remote, "2001:db8::42", 99, 99)
	prev := makeSample(false, clientSample{}, a+b+noise)
	if d := prev.devices[v6]; len(prev.devices) != 1 || d == nil || d.MAC != mac || d.Interface != "br-lan" || d.TotalUpload != 800 || d.TotalDownload != 1050 || !d.Online || d.DownloadBps != 0 {
		t.Fatalf("IPv6 only: %+v", d)
	}
	next := makeSample(true, prev, a+a+flow(remote, v6.String(), 160, 750)+noise)
	if d := next.devices[v4]; len(next.devices) != 1 || d == nil || d.ActiveConns != 2 || d.TotalUpload != 850 || d.TotalDownload != 1060 || d.UploadBps != 50 || d.DownloadBps != 10 || !strings.Contains(next.warning, "[OFFLOAD]") {
		t.Fatalf("merged: %+v; %s", d, next.warning)
	}
	third := makeSample(true, next, a+flow(remote, v6.String(), 160, 750)+flow("2409:123::20", remote, 10, 20))
	if third.devices[v4].TotalUpload != 850 || third.devices[v4].DownloadBps != 0 || third.devices[addr("2409:123::20")].TotalDownload != 20 {
		t.Fatalf("changed baseline or absent prefix client: %+v", third.devices)
	}
	empty := makeSample(true, clientSample{}, strings.ReplaceAll(strings.ReplaceAll(a, "bytes=", "ignored="), "[HW_OFFLOAD]", "[OFFLOAD]"))
	if !strings.Contains(empty.warning, "字节计数") || !strings.Contains(empty.warning, "[OFFLOAD]") {
		t.Fatal(empty.warning)
	}
}

func TestClientBlockTargetsAndArgs(t *testing.T) {
	ip := netip.MustParseAddr
	const mac = "02:11:22:33:44:55"
	s := clientSample{devices: make(clientTable), local: map[netip.Addr]bool{ip("192.168.1.1"): true},
		ipv6Neigh: map[netip.Addr]ipv6Neighbor{ip("2409::5"): {mac, "br-lan", true}, ip("fd00::9"): {"02:11:22:33:44:56", "br-lan", true}}}
	for _, raw := range []string{"192.168.1.9", "192.168.1.1", "8.8.8.8", "fd00::9"} {
		s.devices.device(ip(raw)).MAC = mac
	}
	keys := map[string]bool{"mac:" + mac: true, "ip:192.168.1.1": true, "ip:8.8.8.8": true, "ip:2409::5": true, "ip:2409::99": true, "ip:fe80::1": true}
	got := s.blockedIPs(keys)
	if !slices.Equal(got, []netip.Addr{ip("192.168.1.9"), ip("2409::5")}) {
		t.Fatalf("targets %v", got)
	}
	for _, dir := range []string{"-s", "-d"} {
		if !slices.Equal(conntrackDeleteArgs(got[0], dir), []string{"-D", dir, "192.168.1.9"}) || !slices.Equal(conntrackDeleteArgs(got[1], dir), []string{"-D", dir, "2409::5", "-f", "ipv6"}) {
			t.Fatal("incorrect deletion arguments")
		}
	}
}

func TestClientConntrackResult(t *testing.T) {
	for _, tc := range []struct {
		summary    string
		exit, want int
		fail       bool
	}{
		{"2 flow entries have been deleted.", 0, 2, false}, {"0 flow entries have been deleted.", 1, 0, false}, {"permission denied", 1, 0, true}, {"", 0, 0, true},
	} {
		tool := filepath.Join(t.TempDir(), "conntrack")
		if err := os.WriteFile(tool, []byte(fmt.Sprintf("#!/bin/sh\necho 'conntrack: %s' >&2\nexit %d\n", tc.summary, tc.exit)), 0700); err != nil {
			t.Fatal(err)
		}
		n, err := deleteClientFlows(context.Background(), tool, conntrackDeleteArgs(netip.MustParseAddr("192.168.1.2"), "-s"))
		if n != tc.want || (err != nil) != tc.fail {
			t.Fatalf("%s: %d, %v", tc.summary, n, err)
		}
	}
}
