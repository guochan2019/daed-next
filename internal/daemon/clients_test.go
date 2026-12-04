package daemon

import (
	"net/netip"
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
			list, _ := tracker.snapshot(collect)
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
