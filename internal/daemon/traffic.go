package daemon

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EndpointTarget identifies a configured proxy node server host and port.
type EndpointTarget struct {
	Key  string
	Host string
	Port uint16
}

// EndpointTraffic reports live throughput and cumulative byte counters for a node endpoint.
type EndpointTraffic struct {
	Endpoint      string `json:"endpoint"`
	UploadBps     int64  `json:"uploadBps"`
	DownloadBps   int64  `json:"downloadBps"`
	TotalUpload   int64  `json:"totalUpload"`
	TotalDownload int64  `json:"totalDownload"`
	ActiveConns   int    `json:"activeConns"`
}

// NormalizeEndpointKey returns canonical "host:port" (lowercase host without IPv6 brackets).
func NormalizeEndpointKey(host string, port int) string {
	clean := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if clean == "" || port <= 0 || port > 65535 {
		return ""
	}
	return clean + ":" + strconv.Itoa(port)
}

type addrPortKey struct {
	addr netip.Addr
	port uint16
}

type flowKey struct {
	proto     uint8
	origSrc   netip.Addr
	origDst   netip.Addr
	origSport uint16
	origDport uint16
}

type flowBytes struct {
	tx uint64
	rx uint64
}

type domainCacheEntry struct {
	updatedAt time.Time
	ips       map[netip.Addr]time.Time
}

type endpointTotals struct {
	tx uint64
	rx uint64
}

type nodeTrafficTracker struct {
	mu              sync.Mutex
	acctOnce        sync.Once
	targets         []EndpointTarget
	sampleMu        sync.Mutex
	lookup          map[addrPortKey][]string
	ports           map[uint16]struct{}
	hostCache       map[string]*domainCacheEntry
	resolving       bool
	seededAddrPorts map[addrPortKey][]string
	prevFlows       map[flowKey]flowBytes
	totals          map[string]endpointTotals
	lastSample      time.Time
	lastSnapshot    map[string]EndpointTraffic
}

func newNodeTrafficTracker() *nodeTrafficTracker {
	return &nodeTrafficTracker{
		hostCache:    map[string]*domainCacheEntry{},
		prevFlows:    map[flowKey]flowBytes{},
		totals:       map[string]endpointTotals{},
		lastSnapshot: map[string]EndpointTraffic{},
	}
}

func (t *nodeTrafficTracker) ensureConntrackAcct() {
	if runtime.GOOS != "linux" {
		return
	}
	t.acctOnce.Do(func() {
		const acctSysctl = "/proc/sys/net/netfilter/nf_conntrack_acct"
		b, err := os.ReadFile(acctSysctl)
		if err == nil && strings.TrimSpace(string(b)) == "0" {
			_ = os.WriteFile(acctSysctl, []byte("1\n"), 0o644)
		}
	})
}

func (t *nodeTrafficTracker) SyncTargets(raw []EndpointTarget) {
	t.syncTargets(raw, true)
}

// Normalised targets are immutable once published. Sorting the slice directly
// avoids a second map plus a joined copy of every endpoint name.
func (t *nodeTrafficTracker) syncTargets(raw []EndpointTarget, resolve bool) {
	targets := make([]EndpointTarget, 0, len(raw))
	for _, item := range raw {
		host := strings.ToLower(strings.Trim(strings.TrimSpace(item.Host), "[]"))
		if host == "" || item.Port == 0 {
			continue
		}
		key := host + ":" + strconv.Itoa(int(item.Port))
		targets = append(targets, EndpointTarget{Key: key, Host: host, Port: item.Port})
	}
	slices.SortFunc(targets, func(a, b EndpointTarget) int { return cmp.Compare(a.Key, b.Key) })
	targets = slices.CompactFunc(targets, func(a, b EndpointTarget) bool { return a.Key == b.Key })
	t.mu.Lock()
	changed := !slices.Equal(t.targets, targets)
	if changed {
		if len(targets) < cap(targets)/2 {
			targets = slices.Clone(targets)
		}
		t.targets = targets
		t.lookup, t.ports = nil, nil
		t.lastSnapshot = nil
		totals := make(map[string]endpointTotals)
		for _, target := range targets {
			if prior, ok := t.totals[target.Key]; ok {
				totals[target.Key] = prior
			}
		}
		t.totals = totals
		if len(targets) == 0 {
			t.prevFlows, t.seededAddrPorts = nil, nil
		}
	}
	// Mock traffic is generated locally. In particular, previewing a
	// subscription must not trigger a background DNS lookup per domain.
	if !resolve || len(t.targets) == 0 {
		t.hostCache = make(map[string]*domainCacheEntry)
		t.mu.Unlock()
		return
	}
	if changed || len(t.hostCache) == 0 {
		domains := make(map[string]*domainCacheEntry)
		for _, target := range t.targets {
			host := target.Host
			if _, ok := domains[host]; ok {
				continue
			}
			if _, err := netip.ParseAddr(host); err == nil {
				continue
			}
			entry := t.hostCache[host]
			if entry == nil {
				entry = &domainCacheEntry{}
			}
			domains[host] = entry
		}
		t.hostCache = domains
	}
	if t.resolving || len(t.hostCache) == 0 {
		t.mu.Unlock()
		return
	}
	var pending []string
	initial := false
	now := time.Now()
	for host, entry := range t.hostCache {
		if now.Sub(entry.updatedAt) >= time.Minute {
			pending = append(pending, host)
			initial = initial || entry.updatedAt.IsZero()
		}
	}
	t.resolving = len(pending) > 0
	t.mu.Unlock()
	if len(pending) == 0 {
		return
	}
	done := make(chan struct{})
	go func() { defer close(done); t.resolveDomains(pending) }()
	if initial {
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func (t *nodeTrafficTracker) resolveDomains(domains []string) {
	// Feed a bounded number of workers. Publish results incrementally so
	// large subscriptions don't hold all answers twice until the last one.
	for len(domains) > 0 {
		jobs := make(chan string)
		var workers sync.WaitGroup
		for range min(6, len(domains)) {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for host := range jobs {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
					cancel()
					if err != nil {
						ips = nil
					}
					t.updateHost(host, ips, time.Now())
				}
			}()
		}
		for _, host := range domains {
			jobs <- host
		}
		close(jobs)
		workers.Wait()
		t.mu.Lock()
		// A concurrent subscription update may have added unqueried hosts.
		domains = domains[:0]
		for host, entry := range t.hostCache {
			if entry.updatedAt.IsZero() {
				domains = append(domains, host)
			}
		}
		t.resolving = len(domains) > 0
		t.mu.Unlock()
	}
}

func (t *nodeTrafficTracker) updateHost(host string, ips []netip.Addr, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.hostCache[host]
	if entry == nil {
		return
	}
	entry.updatedAt = now
	for _, ip := range ips {
		if !ip.IsValid() {
			continue
		}
		if entry.ips == nil {
			entry.ips = make(map[netip.Addr]time.Time)
		}
		ip = ip.Unmap()
		if _, ok := entry.ips[ip]; !ok {
			t.lookup, t.ports = nil, nil
		}
		entry.ips[ip] = now
	}
	for ip, last := range entry.ips {
		if now.Sub(last) > 15*time.Minute {
			delete(entry.ips, ip)
			t.lookup, t.ports = nil, nil
		}
	}
}

func cloneTrafficMap(src map[string]EndpointTraffic) map[string]EndpointTraffic {
	if len(src) == 0 {
		return map[string]EndpointTraffic{}
	}
	out := make(map[string]EndpointTraffic, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (t *nodeTrafficTracker) buildLookupLocked() (map[addrPortKey][]string, map[uint16]struct{}, []EndpointTarget) {
	// The caller may hold a prior view during a scan. Never mutate a
	// published index. Target or DNS changes drop it and build a new one.
	if t.lookup != nil {
		return t.lookup, t.ports, t.targets
	}
	ipPortMap := make(map[addrPortKey][]string, len(t.targets))
	ports := make(map[uint16]struct{})

	addMapping := func(ip netip.Addr, port uint16, epKey string) {
		ap := addrPortKey{addr: ip.Unmap(), port: port}
		existing := ipPortMap[ap]
		for _, k := range existing {
			if k == epKey {
				return
			}
		}
		ipPortMap[ap] = append(existing, epKey)
		ports[port] = struct{}{}
	}

	for _, target := range t.targets {
		if ip, err := netip.ParseAddr(target.Host); err == nil {
			addMapping(ip, target.Port, target.Key)
			continue
		}
		if entry := t.hostCache[target.Host]; entry != nil {
			for ip := range entry.ips {
				addMapping(ip, target.Port, target.Key)
			}
		}
	}
	t.lookup, t.ports = ipPortMap, ports
	return ipPortMap, ports, t.targets
}

func (t *nodeTrafficTracker) Sample(running, mockMode bool, tickSeq uint64) map[string]EndpointTraffic {
	if mockMode {
		t.mu.Lock()
		defer t.mu.Unlock()
		if !running || len(t.targets) == 0 {
			return map[string]EndpointTraffic{}
		}
		primary := t.targets[0]
		tf := float64(tickSeq)
		down := int64(760_000 + 580_000*math.Sin(tf*0.45))
		up := int64(165_000 + 95_000*math.Cos(tf*0.55))
		if down < 24_000 {
			down = 24_000
		}
		if up < 8_000 {
			up = 8_000
		}
		tot := t.totals[primary.Key]
		tot.rx += uint64(down)
		tot.tx += uint64(up)
		t.totals[primary.Key] = tot
		return map[string]EndpointTraffic{
			primary.Key: {
				Endpoint:      primary.Key,
				UploadBps:     up,
				DownloadBps:   down,
				TotalUpload:   int64(tot.tx),
				TotalDownload: int64(tot.rx),
				ActiveConns:   6,
			},
		}
	}

	if runtime.GOOS != "linux" || !running {
		return map[string]EndpointTraffic{}
	}

	t.sampleMu.Lock()
	defer t.sampleMu.Unlock()
	t.ensureConntrackAcct()

	now := time.Now()
	t.mu.Lock()
	if !t.lastSample.IsZero() && now.Sub(t.lastSample) < 800*time.Millisecond {
		cached := cloneTrafficMap(t.lastSnapshot)
		t.mu.Unlock()
		return cached
	}
	ipPortMap, trackedPorts, targetsCopy := t.buildLookupLocked()
	if len(targetsCopy) == 0 || len(trackedPorts) == 0 {
		t.prevFlows, t.seededAddrPorts, t.lastSnapshot = nil, nil, nil
		t.mu.Unlock()
		return map[string]EndpointTraffic{}
	}
	t.mu.Unlock()

	f, err := os.Open("/proc/net/nf_conntrack")
	if err != nil {
		return map[string]EndpointTraffic{}
	}
	parsed, truncated := scanConntrackFlows(f, trackedPorts, ipPortMap)
	f.Close()

	t.mu.Lock()
	defer t.mu.Unlock()
	if !slices.Equal(t.targets, targetsCopy) {
		return cloneTrafficMap(t.lastSnapshot)
	}
	return t.applyScannedFlowsLocked(parsed, truncated, now, ipPortMap, targetsCopy)
}

const maxTrackedFlows = 65536

type scannedFlow struct {
	key    flowKey
	bytes  flowBytes
	active bool
}

func scanConntrackFlows(
	r io.Reader,
	trackedPorts map[uint16]struct{},
	ipPortMap map[addrPortKey][]string,
) ([]scannedFlow, bool) {
	var out []scannedFlow
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 4096)
	scanner.Buffer(buf, 256*1024)

	linesRead := 0
	truncated := false
	for scanner.Scan() {
		linesRead++
		if linesRead > maxTrackedFlows {
			truncated = true
			break
		}
		fk, curBytes, active, ok := parseConntrackProxyFlowBytes(scanner.Bytes(), trackedPorts, ipPortMap)
		if !ok {
			continue
		}
		out = append(out, scannedFlow{key: fk, bytes: curBytes, active: active})
	}
	return out, truncated || scanner.Err() != nil
}

func (t *nodeTrafficTracker) sampleFromReaderLocked(
	r io.Reader,
	now time.Time,
	ipPortMap map[addrPortKey][]string,
	trackedPorts map[uint16]struct{},
	targets []EndpointTarget,
) map[string]EndpointTraffic {
	parsed, truncated := scanConntrackFlows(r, trackedPorts, ipPortMap)
	return t.applyScannedFlowsLocked(parsed, truncated, now, ipPortMap, targets)
}

func (t *nodeTrafficTracker) applyScannedFlowsLocked(
	parsed []scannedFlow,
	truncated bool,
	now time.Time,
	ipPortMap map[addrPortKey][]string,
	targets []EndpointTarget,
) map[string]EndpointTraffic {
	var dt float64
	if !t.lastSample.IsZero() {
		dt = now.Sub(t.lastSample).Seconds()
	}

	nextFlows := make(map[flowKey]flowBytes, len(parsed))
	deltaTxByEP := make(map[string]uint64)
	deltaRxByEP := make(map[string]uint64)
	connsByEP := make(map[string]int)

	for _, item := range parsed {
		fk := item.key
		if _, duplicate := nextFlows[fk]; duplicate {
			continue
		}
		curBytes := item.bytes
		ap := addrPortKey{addr: fk.origDst, port: fk.origDport}
		endpoints := ipPortMap[ap]
		if len(endpoints) == 0 {
			continue
		}

		nextFlows[fk] = curBytes

		if item.active {
			for _, ep := range endpoints {
				connsByEP[ep]++
			}
		}

		if len(t.seededAddrPorts[ap]) == 0 {
			continue
		}

		var dTx, dRx uint64
		if prev, existed := t.prevFlows[fk]; existed {
			if curBytes.tx >= prev.tx {
				dTx = curBytes.tx - prev.tx
			} else {
				dTx = curBytes.tx
			}
			if curBytes.rx >= prev.rx {
				dRx = curBytes.rx - prev.rx
			} else {
				dRx = curBytes.rx
			}
		} else if dt > 0 {
			// Brand-new connection opened after this endpoint was already seeded
			dTx = curBytes.tx
			dRx = curBytes.rx
		}

		if dTx > 0 || dRx > 0 {
			for _, ep := range endpoints {
				deltaTxByEP[ep] += dTx
				deltaRxByEP[ep] += dRx
			}
		}
	}

	// Previous samples may fill in missing counters on a partial read.
	// Never accumulate every historical flow across repeated truncations.
	if truncated {
		for fk, fb := range t.prevFlows {
			if len(nextFlows) >= maxTrackedFlows {
				break
			}
			if _, present := nextFlows[fk]; !present && len(ipPortMap[addrPortKey{fk.origDst, fk.origDport}]) > 0 {
				nextFlows[fk] = fb
			}
		}
	}
	t.seededAddrPorts = ipPortMap
	t.prevFlows = nextFlows
	t.lastSample = now

	snapshot := make(map[string]EndpointTraffic)
	for _, target := range targets {
		dTx := deltaTxByEP[target.Key]
		dRx := deltaRxByEP[target.Key]
		tot := t.totals[target.Key]
		tot.tx += dTx
		tot.rx += dRx
		if dTx != 0 || dRx != 0 {
			t.totals[target.Key] = tot
		}

		var upBps, downBps int64
		if dt > 0.05 {
			upBps = int64(float64(dTx) / dt)
			downBps = int64(float64(dRx) / dt)
		}
		conns := connsByEP[target.Key]
		if upBps > 0 || downBps > 0 || tot.tx > 0 || tot.rx > 0 || conns > 0 {
			snapshot[target.Key] = EndpointTraffic{
				Endpoint:      target.Key,
				UploadBps:     upBps,
				DownloadBps:   downBps,
				TotalUpload:   int64(tot.tx),
				TotalDownload: int64(tot.rx),
				ActiveConns:   conns,
			}
		}
	}

	t.lastSnapshot = snapshot
	return cloneTrafficMap(snapshot)
}

func extractKVValue(s, prefix string) (string, string, bool) {
	idx := strings.Index(s, prefix)
	if idx < 0 {
		return "", "", false
	}
	rest := s[idx+len(prefix):]
	end := strings.IndexByte(rest, ' ')
	if end < 0 {
		return rest, "", true
	}
	return rest[:end], rest[end+1:], true
}

func parseUint16Fast(s string) (uint16, bool) {
	if len(s) == 0 || len(s) > 5 {
		return 0, false
	}
	var n uint32
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + uint32(c-'0')
	}
	if n == 0 || n > 65535 {
		return 0, false
	}
	return uint16(n), true
}

func parseUint64Fast(s string) (uint64, bool) {
	if len(s) == 0 || len(s) > 20 {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		digit := uint64(c - '0')
		if n > (math.MaxUint64-digit)/10 {
			return 0, false
		}
		n = n*10 + digit
	}
	return n, true
}

// parseConntrackProxyFlow parses a single /proc/net/nf_conntrack line if and only if
// its original destination (dst:dport) matches a tracked proxy endpoint.
func parseConntrackProxyFlow(
	line string,
	trackedPorts map[uint16]struct{},
	ipPortMap map[addrPortKey][]string,
) (flowKey, flowBytes, bool, bool) {
	return parseConntrackProxyFlowBytes([]byte(line), trackedPorts, ipPortMap)
}

func streamKV(line []byte, prefix string) ([]byte, []byte, bool) {
	_, tail, ok := bytes.Cut(line, []byte(prefix))
	if !ok {
		return nil, nil, false
	}
	value, rest, _ := bytes.Cut(tail, []byte(" "))
	return value, rest, true
}

func parseConntrackProxyFlowBytes(
	line []byte,
	trackedPorts map[uint16]struct{},
	ipPortMap map[addrPortKey][]string,
) (flowKey, flowBytes, bool, bool) {
	// Fast path 1: check first dport= before parsing IPs or splitting tokens
	dportStr, afterOrigDport, ok := streamKV(line, "dport=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	origDport, ok := parseUint16Fast(string(dportStr))
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	if _, tracked := trackedPorts[origDport]; !tracked {
		return flowKey{}, flowBytes{}, false, false
	}

	// Fast path 2: check first dst= against tracked IP+Port map
	origSrcStr, afterOrigSrc, ok := streamKV(line, "src=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	origDstStr, afterOrigDst, ok := streamKV(afterOrigSrc, "dst=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	origDst, err := netip.ParseAddr(string(origDstStr))
	if err != nil {
		return flowKey{}, flowBytes{}, false, false
	}
	origDst = origDst.Unmap()
	if len(ipPortMap[addrPortKey{addr: origDst, port: origDport}]) == 0 {
		return flowKey{}, flowBytes{}, false, false
	}

	origSrc, err := netip.ParseAddr(string(origSrcStr))
	if err != nil {
		return flowKey{}, flowBytes{}, false, false
	}
	origSrc = origSrc.Unmap()

	sportStr, _, ok := streamKV(afterOrigDst, "sport=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	origSport, ok := parseUint16Fast(string(sportStr))
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}

	// Original direction bytes (Upload TX from router to proxy node)
	txBytesStr, afterOrigBytes, ok := streamKV(afterOrigDport, "bytes=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	txBytes, ok := parseUint64Fast(string(txBytesStr))
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}

	// Reply direction bytes (Download RX from proxy node to router)
	rxBytesStr, _, ok := streamKV(afterOrigBytes, "bytes=")
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}
	rxBytes, ok := parseUint64Fast(string(rxBytesStr))
	if !ok {
		return flowKey{}, flowBytes{}, false, false
	}

	var proto uint8 = 6
	isUDP := bytes.Contains(line[:minInt(len(line), 36)], []byte(" udp "))
	if isUDP {
		proto = 17
	}
	active := false
	if isUDP {
		active = !bytes.Contains(line, []byte("[UNREPLIED]"))
	} else {
		active = bytes.Contains(line, []byte("ESTABLISHED"))
	}

	return flowKey{
		proto:     proto,
		origSrc:   origSrc,
		origDst:   origDst,
		origSport: origSport,
		origDport: origDport,
	}, flowBytes{tx: txBytes, rx: rxBytes}, active, true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
