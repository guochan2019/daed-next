package daemon

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

// Use the same single WAN for live rates and daily byte counters. Summing
// every physical interface counts forwarded traffic on both sides of a router.
func (m *Manager) SetUsageWAN(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if name = strings.TrimSpace(name); name != m.wanIface {
		m.wanIface = name
		m.lastNetSample = time.Time{}
	}
}

func (m *Manager) WANBytes() (iface string, upload, download uint64, ok bool) {
	m.mu.Lock()
	name := m.wanIface
	m.mu.Unlock()
	iface, rx, tx, ok := readLinuxNetDev(name)
	return iface, uint64(tx), uint64(rx), ok
}

func readLinuxNetDev(name string) (string, int64, int64, bool) {
	if name == "" || name == "auto" || strings.ContainsAny(name, ", ") {
		name = detectDefaultRouteIface()
	}
	if name == "" {
		return "", 0, 0, false
	}
	return readWANCounters("/proc/net/dev", name)
}

func readWANCounters(path, name string) (string, int64, int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, 0, false
	}
	defer f.Close()
	return scanWANCounters(f, name)
}

// Linux renders short, fixed-column records in procfs. Bound the temporary
// buffer by a single row, independently of the number of interfaces or routes.
func scanWANCounters(r io.Reader, name string) (string, int64, int64, bool) {
	var buf [512]byte
	scanner := bufio.NewScanner(r)
	scanner.Buffer(buf[:], len(buf))
	for scanner.Scan() {
		line := scanner.Bytes()
		idx := bytes.LastIndexByte(line, ':')
		if idx <= 0 || string(bytes.TrimSpace(line[:idx])) != name {
			continue
		}
		var rx int64
		col := 0
		for field := range bytes.FieldsSeq(line[idx+1:]) {
			if col == 0 || col == 8 {
				n, err := strconv.ParseUint(string(field), 10, 63)
				if err != nil {
					return "", 0, 0, false
				}
				if col == 8 {
					return name, rx, int64(n), true
				}
				rx = int64(n)
			}
			col++
		}
		break
	}
	return "", 0, 0, false
}

func detectDefaultRouteIface() string {
	if name := readDefaultRoute("/proc/net/route", false); name != "" {
		return name
	}
	return readDefaultRoute("/proc/net/ipv6_route", true)
}

func readDefaultRoute(path string, ipv6 bool) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	return scanDefaultRoute(f, ipv6)
}

func scanDefaultRoute(r io.Reader, ipv6 bool) string {
	// Keep only the winning name, not a substring of the full routing table.
	var best [16]byte // Linux IFNAMSIZ
	var size int
	var metric uint64
	var buf [512]byte
	scanner := bufio.NewScanner(r)
	scanner.Buffer(buf[:], len(buf))
	for scanner.Scan() {
		var fields [10][]byte
		i := 0
		for field := range bytes.FieldsSeq(scanner.Bytes()) {
			// Most rows are non-default routes. Skip their remaining columns.
			if !ipv6 && i == 1 && string(field) != "00000000" {
				break
			}
			if ipv6 && i == 0 && string(field) != "00000000000000000000000000000000" {
				break
			}
			fields[i] = field
			i++
			if i == len(fields) {
				break
			}
		}
		var name, flags, priority []byte
		base := 10
		if ipv6 {
			// Destination and source prefix lengths must both be zero.
			if i < 10 || string(fields[1]) != "00" || string(fields[3]) != "00" {
				continue
			}
			name, flags, priority, base = fields[9], fields[8], fields[5], 16
		} else {
			// A destination of zero alone also matches a split default (/1).
			if i < 8 || string(fields[7]) != "00000000" {
				continue
			}
			name, flags, priority = fields[0], fields[3], fields[6]
		}
		if len(name) >= len(best) || string(name) == "lo" {
			continue
		}
		// Require RTF_UP and ignore RTF_REJECT (includes the IPv6 null route).
		bits, err := strconv.ParseUint(string(flags), 16, 32)
		if err != nil || bits&1 == 0 || bits&0x200 != 0 {
			continue
		}
		prio, err := strconv.ParseUint(string(priority), base, 32)
		if err != nil || (size != 0 && prio >= metric) {
			continue
		}
		size = copy(best[:], name)
		metric = prio
		if metric == 0 {
			break
		}
	}
	if scanner.Err() != nil {
		return ""
	}
	return string(best[:size])
}
