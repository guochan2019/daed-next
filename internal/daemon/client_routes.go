package daemon

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

type ClientRouteStat struct {
	Outbound   string `json:"outbound"`
	Dialer     string `json:"dialer,omitempty"`
	DialerName string `json:"dialerName,omitempty"`
	Hits       int    `json:"hits"`
	LastSeen   string `json:"lastSeen,omitempty"`
}

type ClientRecentConn struct {
	Time       string `json:"time,omitempty"`
	Target     string `json:"target"`
	TargetIP   string `json:"targetIP,omitempty"`
	SourceIP   string `json:"sourceIP,omitempty"`
	SourcePort uint16 `json:"sourcePort,omitempty"`
	Network    string `json:"network,omitempty"`
	Outbound   string `json:"outbound"`
	Dialer     string `json:"dialer,omitempty"`
	DialerName string `json:"dialerName,omitempty"`
}

const clientLogWindow = 256 << 10

func (d *ClientDevice) resolveAliases(names map[string]string) {
	for i := range d.Routes {
		r := &d.Routes[i]
		r.DialerName = names[r.Dialer]
	}
	for i := range d.RecentConns {
		c := &d.RecentConns[i]
		c.DialerName = names[c.Dialer]
	}
}

// Lines arrive newest first. Keep the latest eight distinct exits and thirty details.
func (d *ClientDevice) record(c ClientRecentConn) {
	if len(d.RecentConns) < 30 {
		d.RecentConns = append(d.RecentConns, c)
	}
	for i := range d.Routes {
		r := &d.Routes[i]
		if r.Outbound == c.Outbound && r.Dialer == c.Dialer {
			r.Hits++
			return
		}
	}
	if len(d.Routes) < 8 {
		d.Routes = append(d.Routes, ClientRouteStat{Outbound: c.Outbound, Dialer: c.Dialer, Hits: 1, LastSeen: c.Time})
	}
}

// Consume logfmt values without interpreting fields inside a quoted message.
func logValue(s string) (string, string) {
	if !strings.HasPrefix(s, "\"") {
		value, rest, _ := strings.Cut(s, " ")
		return value, rest
	}
	for i := 1; i < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '"' {
			value, err := strconv.Unquote(s[:i+1])
			if err != nil {
				return "", ""
			}
			return value, s[i+1:]
		}
	}
	return "", ""
}

func parseClientLine(line string, local map[netip.Addr]bool) (netip.Addr, string, ClientRecentConn) {
	var c ClientRecentConn
	var msg, mac, qname, targetIP string
	if strings.Contains(line, "\x1b") {
		line = logANSI.ReplaceAllString(line, "")
	}
	if stamp := coreLogTimePattern.FindStringSubmatch(line); stamp != nil {
		c.Time = stamp[1]
		line = line[len(stamp[0]):]
	}
	// dae's text formatter can print the message positionally, ahead of key=value fields.
	if before, after, ok := strings.Cut(line, " <-> "); ok && !strings.Contains(before, "msg=") {
		prefix := strings.Fields(before)
		if len(prefix) > 0 {
			target, rest, _ := strings.Cut(after, " ")
			msg = prefix[len(prefix)-1] + " <-> " + target
			line = rest
		}
	}
	for len(line) > 0 {
		line = strings.TrimLeft(line, " \t\r")
		i := strings.IndexAny(line, "= \t")
		if i < 0 {
			break
		}
		key := line[:i]
		if line[i] != '=' {
			line = line[i+1:]
			continue
		}
		var v string
		line = line[i+1:]
		if key == "msg" && !strings.HasPrefix(line, "\"") && strings.Contains(line, " <-> ") {
			src, rest, _ := strings.Cut(line, " <-> ")
			dst, remaining, _ := strings.Cut(rest, " ")
			v, line = src+" <-> "+dst, remaining
		} else {
			v, line = logValue(line)
		}
		switch key {
		case "msg":
			msg = v
		case "time":
			c.Time = v
		case "mac":
			mac = v
		case "dialer":
			c.Dialer = v
		case "network":
			c.Network = v
		case "outbound":
			c.Outbound = v
		case "ip":
			targetIP = v
		case "_qname":
			qname = v
		}
	}
	src, target, ok := strings.Cut(msg, " <-> ")
	if !ok || c.Outbound == "" || strings.Contains(strings.ToLower(c.Network), "dns") {
		return netip.Addr{}, "", ClientRecentConn{}
	}
	addr, err := netip.ParseAddrPort(src)
	if err != nil {
		return netip.Addr{}, "", ClientRecentConn{}
	}
	ip := addr.Addr().Unmap()
	if local[ip] || ip.IsLoopback() {
		return netip.Addr{}, "", ClientRecentConn{}
	}
	host, port, err := net.SplitHostPort(target)
	if err != nil || host == "" || (port == "53" && qname != "") {
		return netip.Addr{}, "", ClientRecentConn{}
	}
	if dest, err := netip.ParseAddrPort(targetIP); err == nil {
		if hiddenClientTarget(dest.Addr(), local) {
			return netip.Addr{}, "", ClientRecentConn{}
		}
		c.TargetIP = dest.Addr().Unmap().String()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if dst, err := netip.ParseAddr(host); err == nil {
		if hiddenClientTarget(dst, local) {
			return netip.Addr{}, "", ClientRecentConn{}
		}
	} else if host == "localhost" || strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".local") {
		return netip.Addr{}, "", ClientRecentConn{}
	}
	c.Target = target
	c.SourceIP = ip.String()
	c.SourcePort = addr.Port()
	return ip, mac, c
}

func hiddenClientTarget(dst netip.Addr, local map[netip.Addr]bool) bool {
	dst = dst.Unmap().WithZone("")
	return local[dst] || dst.IsPrivate() || !dst.IsGlobalUnicast()
}

func (s *clientSample) readRoutes(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return "no_log"
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "no_log"
	}
	offset := max(int64(0), st.Size()-clientLogWindow)
	buf := make([]byte, st.Size()-offset)
	if _, err = f.ReadAt(buf, offset); err != nil {
		return "no_log"
	}
	if offset > 0 {
		_, buf, _ = bytes.Cut(buf, []byte("\n"))
	}
	byMAC := make(map[string]*ClientDevice)
	for _, d := range s.devices {
		if d.MAC != "" {
			byMAC[strings.ToLower(d.MAC)] = d
		}
	}
	status := "waiting"
	for len(buf) > 0 {
		i := bytes.LastIndexByte(buf, '\n')
		line := buf[i+1:]
		buf = buf[:max(i, 0)]
		if len(line) > 16384 || !bytes.Contains(line, []byte("<->")) {
			continue
		}
		ip, mac, c := parseClientLine(strings.TrimSpace(string(line)), s.local)
		if c.Outbound == "" {
			continue
		}
		d := s.devices[s.owner(ip)]
		if d == nil && mac != "" {
			d = byMAC[clientMAC(mac)]
		}
		if d == nil {
			continue
		}
		d.record(c)
		status = "active"
	}
	return status
}

func mockRoutes(devices []ClientDevice) {
	names := map[string]string{"hk_01": "香港 IEPL 01", "sg_02": "新加坡 02"}
	now := time.Now().Truncate(time.Minute)
	for i, entries := range [][][3]string{
		{{"proxy", "hk_01", "github.com:443"}, {"direct", "", "www.baidu.com:443"}, {"proxy", "hk_01", "api.github.com:443"}, {"block", "", "ads.example.com:443"}},
		{{"direct", "", "music.163.com:443"}, {"proxy", "hk_01", "www.apple.com:443"}},
		{{"streaming", "sg_02", "www.netflix.com:443"}, {"streaming", "sg_02", "video.example.com:443"}},
	} {
		for j, entry := range entries {
			stamp := now.Add(-time.Duration(i*7+j*19+3) * time.Second)
			devices[i].record(ClientRecentConn{Time: stamp.Format(time.RFC3339), Target: entry[2], Network: "tcp4", Outbound: entry[0], Dialer: entry[1]})
		}
		devices[i].resolveAliases(names)
	}
}
