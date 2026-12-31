package compiler

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"daed-next/internal/model"
)

// TraceInput describes one hypothetical packet, never a request to dial it.
type TraceInput struct {
	Domain      string `json:"domain"`
	Destination string `json:"destination"`
	Source      string `json:"source"`
	Port        int    `json:"port"`
	SourcePort  int    `json:"sourcePort"`
	Protocol    string `json:"protocol"`
	Process     string `json:"process"`
	MAC         string `json:"mac"`
}
type TraceRow struct {
	Line       int    `json:"line"`
	Expression string `json:"expression"`
	Outbound   string `json:"outbound"`
	Result     string `json:"result"`
	Reason     string `json:"reason,omitempty"`
}
type RoutingTrace struct {
	Rows      []TraceRow `json:"rows"`
	Outbound  string     `json:"outbound,omitempty"`
	Uncertain bool       `json:"uncertain"`
}
type GeoLookup func(kind, code, value string) (match, known bool)

func ValidHostName(domain string) bool {
	_, err := netip.ParseAddr(domain)
	return len(domain) <= 253 && validDNSHostRe.MatchString(domain) && err != nil
}

func (q *TraceInput) normalize() error {
	q.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(q.Domain), "."))
	if q.Domain == "" && q.Destination == "" {
		return fmt.Errorf("请填写域名或目标 IP")
	}
	if q.Domain != "" && !ValidHostName(q.Domain) {
		return fmt.Errorf("域名无效，请填写不含协议和路径的域名")
	}
	for _, v := range []string{q.Destination, q.Source} {
		if v != "" {
			if ip, e := netip.ParseAddr(v); e != nil || ip.Zone() != "" {
				return fmt.Errorf("IP 地址无效")
			}
		}
	}
	if len(q.Process) > 128 || q.Port < 0 || q.Port > 65535 || q.SourcePort < 0 || q.SourcePort > 65535 || (q.Protocol != "tcp" && q.Protocol != "udp") {
		return fmt.Errorf("请检查端口、进程名及协议")
	}
	if q.MAC != "" {
		hw, e := net.ParseMAC(q.MAC)
		if e != nil || len(hw) != 6 {
			return fmt.Errorf("设备 MAC 地址无效")
		}
		q.MAC = hw.String()
	}
	return nil
}

// TraceRouting walks the compiled block, including injected exceptions and UCI
// rules. An unknown predicate can never silently turn into a definite match.
func TraceRouting(config string, q TraceInput, geo GeoLookup) (RoutingTrace, error) {
	var trace RoutingTrace
	if err := q.normalize(); err != nil {
		return trace, err
	}
	body, ok := extractTopLevelBlocks(config)["routing"]
	if !ok || len(body) > 2<<20 {
		return trace, fmt.Errorf("缺少分流配置或配置过大")
	}
	var fallback TraceRow
	lineBase := strings.Count(config[:strings.LastIndex(config, body)], "\n") + 1
	for i, raw := range strings.Split(body, "\n") {
		line := stripInlineComment(raw)
		if line == "" {
			continue
		}
		if len(trace.Rows) >= 4096 {
			return RoutingTrace{}, fmt.Errorf("规则超过 4096 条，无法完整模拟")
		}
		row := TraceRow{Line: lineBase + i, Expression: line, Result: "unknown"}
		if strings.HasPrefix(line, "fallback:") {
			row.Outbound = strings.TrimSpace(strings.TrimPrefix(line, "fallback:"))
			if fallback.Line != 0 || row.Outbound == "" {
				return RoutingTrace{}, fmt.Errorf("默认出口配置无效")
			}
			row.Result = "fallback"
			fallback = row
			continue
		}
		rule, parsed := parseSingleRoutingLine(line, "", i, true)
		if !parsed || rule.RawExpr != "" || strings.Count(line, "->") != 1 {
			row.Reason = "无法静态判断该语句"
		} else {
			row.Outbound = rule.Outbound
			row.Result, row.Reason = traceConditions(rule.Conditions, q, geo)
		}
		if len(row.Expression) > 512 {
			runes := []rune(row.Expression)
			row.Expression = string(runes[:min(240, len(runes))]) + "…"
		}
		if row.Result == "unknown" {
			trace.Uncertain = true
		}
		trace.Rows = append(trace.Rows, row)
		if row.Result == "matched" {
			if !trace.Uncertain {
				trace.Outbound = row.Outbound
			}
			return trace, nil
		}
	}
	if fallback.Line == 0 {
		return RoutingTrace{}, fmt.Errorf("未找到分流默认出口，请检查 DSL")
	}
	trace.Rows = append(trace.Rows, fallback)
	if !trace.Uncertain {
		trace.Outbound = fallback.Outbound
	}
	return trace, nil
}

func traceConditions(conds []model.RoutingCondition, q TraceInput, geo GeoLookup) (string, string) {
	var why string
	for _, c := range conds {
		matched, unknown := false, false
		if strings.Contains(c.Value, "\\") || strings.Contains(c.Value, ",") && strings.ContainsAny(c.Value, "'\"") && !simpleArgs.MatchString(c.Value) {
			unknown = true
		} else {
			for _, raw := range strings.Split(c.Value, ",") {
				yes, known := traceValue(c.Field, unquoteDSLValue(raw), q, geo)
				if known && yes {
					matched = true
					unknown = false
					break
				}
				unknown = unknown || !known
			}
		}
		if unknown {
			why = c.Field + " 需要补充输入或核对规则数据"
			continue
		}
		if matched == c.Negate {
			return "miss", c.Field + " 不匹配"
		}
	}
	if why != "" {
		return "unknown", why
	}
	return "matched", "全部条件匹配"
}

var simpleArgs = regexp.MustCompile(`^(\s*('[^',]*'|"[^",]*"|[^,'"]+)\s*,)*\s*('[^',]*'|"[^",]*"|[^,'"]+)\s*$`)

func traceValue(field, v string, q TraceInput, geo GeoLookup) (bool, bool) {
	if v == "" {
		return false, false
	}
	switch field {
	case "domain":
		if q.Domain == "" {
			return false, false
		}
		key, val, has := strings.Cut(v, ":")
		if !has {
			return false, false
		}
		val = unquoteDSLValue(val)
		if val == "" {
			return false, false
		}
		switch key {
		case "full":
			return strings.EqualFold(q.Domain, val), true
		case "suffix":
			return DomainSuffix(q.Domain, strings.ToLower(val)), true
		case "keyword":
			return strings.Contains(q.Domain, strings.ToLower(val)), true
		case "geosite":
			if geo != nil {
				return geo(key, val, q.Domain)
			}
		case "regex", "regexp":
			if len(val) > 512 {
				return false, false
			}
			r, e := regexp.Compile(val)
			if e == nil {
				return r.MatchString(q.Domain), true
			}
		}
	case "dip", "sip", "ipversion":
		s := q.Destination
		if field == "sip" {
			s = q.Source
		}
		ip, err := netip.ParseAddr(s)
		if err != nil {
			return false, false
		}
		if field == "ipversion" {
			return (v == "4" && ip.Is4()) || (v == "6" && ip.Is6()), v == "4" || v == "6"
		}
		if strings.HasPrefix(v, "geoip:") && geo != nil {
			return geo("geoip", unquoteDSLValue(strings.TrimPrefix(v, "geoip:")), s)
		}
		if prefix, e := netip.ParsePrefix(v); e == nil {
			return prefix.Contains(ip), true
		}
		addr, e := netip.ParseAddr(v)
		return addr == ip, e == nil
	case "dport", "sport":
		p := q.Port
		if field == "sport" {
			p = q.SourcePort
		}
		if p == 0 {
			return false, false
		}
		a, b, pair := strings.Cut(v, "-")
		if !pair {
			b = a
		}
		lo, e1 := strconv.Atoi(a)
		hi, e2 := strconv.Atoi(b)
		return p >= lo && p <= hi, e1 == nil && e2 == nil && lo >= 0 && lo <= hi && hi <= 65535
	case "l4proto":
		return q.Protocol == v, v == "tcp" || v == "udp"
	case "pname":
		return v == q.Process, true // Empty process denotes forwarded LAN traffic.
	case "mac":
		hw, e := net.ParseMAC(v)
		return hw.String() == q.MAC, e == nil && q.MAC != ""
	}
	return false, false
}

func DomainSuffix(name, suffix string) bool {
	return name == suffix || strings.HasSuffix(name, "."+suffix)
}
