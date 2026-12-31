package compiler

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"daed-next/internal/model"
)

type uciSection struct {
	Type     string `json:".type"`
	Index    int    `json:".index"`
	ID       string `json:".name"`
	Enabled  string
	Name     string
	Remark   string
	URL      string
	Policy   string
	Subtags  []string
	Include  string `json:"filter_include"`
	Exclude  string `json:"filter_exclude"`
	Match    string
	Outbound string
	LogLevel string `json:"log_level"`
	IPv6     string `json:"ipv6_proxy"`
	Mode     string `json:"ipv6_mode"`
}
type UCIPolicy struct {
	LogLevel      string
	Proxy         bool
	Mode          string
	Native        bool
	subscriptions []string
	groups        []model.Group
	rules         []model.RoutingRule
	targets       map[string]bool
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

const aaaaRule = "qtype(aaaa) && !qname(geosite:cn, geosite:private) -> reject"

// An IPv6 /0 also matches IPv4-mapped keys in dae's shared IP prefix trie.
const ProbeDirectRule = "pname(daestudio-probe) -> must_direct"
const ipv6Direct = "ipversion(6) -> direct"

// Only migrate a file identical to this panel's previous generated output.
// Hand-edited files and saved drafts await an explicit apply.
func (p *UCIPolicy) IPv6Upgrade(st model.AppState, installed string) (string, bool) {
	if p == nil || p.Proxy {
		return "", false
	}
	current := p.Render(st)
	const routingStart = "\nrouting {\n    "
	if installed == current {
		return "", false
	}
	legacy := p.render(st, true)
	if installed == legacy {
		return current, true
	}
	previous := strings.Replace(legacy, routingStart+ProbeDirectRule+"\n", "\nrouting {\n", 1)
	old := strings.Replace(previous, routingStart+ipv6Direct+"\n", routingStart+"dip('::/0') -> direct\n", 1)
	if installed != previous && installed != old {
		return "", false
	}
	return current, true
}

func ParseUCIPolicy(data []byte) (*UCIPolicy, []string, error) {
	var doc struct{ Values map[string]uciSection }
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, nil, err
	}
	main, ok := doc.Values["config"]
	if !ok || main.Type != "main" {
		return nil, nil, fmt.Errorf("缺少 main.config")
	}
	p := &UCIPolicy{LogLevel: main.LogLevel, Proxy: main.IPv6 == "1", Mode: main.Mode, targets: map[string]bool{"direct": true, "must_direct": true, "block": true}}
	if main.IPv6 != "" && main.IPv6 != "0" && main.IPv6 != "1" {
		return nil, nil, fmt.Errorf("无效 ipv6_proxy")
	}
	switch p.Mode {
	case "":
		p.Mode = "cn_direct_block_foreign_aaaa"
	case "cn_direct_block_foreign_aaaa", "direct_all", "ipv4_only":
	default:
		return nil, nil, fmt.Errorf("无效 ipv6_mode")
	}
	sections := make([]uciSection, 0, len(doc.Values))
	for id, s := range doc.Values {
		s.ID = id
		sections = append(sections, s)
	}
	sort.Slice(sections, func(i, j int) bool {
		if sections[i].Index == sections[j].Index {
			return sections[i].ID < sections[j].ID
		}
		return sections[i].Index < sections[j].Index
	})
	active := map[string]bool{}
	for _, s := range sections {
		if s.Type != "subscription" {
			continue
		}
		p.Native = true
		if s.Enabled == "0" || s.Name == "" || s.URL == "" {
			continue
		}
		u, err := url.Parse(s.URL)
		if !identifier.MatchString(s.Name) || active[s.Name] || err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, nil, fmt.Errorf("订阅 %s 的标识或 URL 无效或重复", s.ID)
		}
		active[s.Name] = true
		// Percent-encode apostrophes to preserve the URL through dae's literal lexer.
		p.subscriptions = append(p.subscriptions, s.Name+": '"+strings.ReplaceAll(strings.ReplaceAll(s.URL, "'", "%27"), "\\", "%5C")+"'")
	}
	var warnings []string
	for _, s := range sections {
		if s.Type != "group" {
			continue
		}
		if s.Enabled == "0" {
			p.Native = true
			continue
		}
		if !identifier.MatchString(s.Name) || p.targets[s.Name] {
			return nil, nil, fmt.Errorf("策略组标识无效或重复：%s", s.Name)
		}
		policy := s.Policy
		if policy == "" {
			policy = "min_moving_avg"
		}
		switch policy {
		case "fixed(0)", "min_moving_avg", "min_avg10", "min", "random":
		default:
			return nil, nil, fmt.Errorf("无效选路策略：%s", policy)
		}
		if s.Name != "proxy" || policy != "min_moving_avg" || len(s.Subtags) > 0 || s.Include != "" || s.Exclude != "流量|到期|官网|重置|套餐|过期" {
			p.Native = true
		}
		var bindings, conditions []string
		for _, tag := range s.Subtags {
			if active[tag] {
				bindings = append(bindings, tag)
			}
		}
		if len(bindings) > 0 {
			conditions = append(conditions, "subtag("+strings.Join(bindings, ", ")+")")
		} else if len(s.Subtags) > 0 {
			conditions = append(conditions, "name(regex: 'a^')")
			warnings = append(warnings, "策略组 "+s.Name+" 没有可用的绑定机场")
		}
		for i, v := range []string{s.Include, s.Exclude} {
			if v == "" {
				continue
			}
			if _, err := regexp.Compile(v); err != nil || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				return nil, nil, fmt.Errorf("策略组 %s 正则无效", s.Name)
			}
			// dae strips the delimiters without interpreting escape sequences.
			v = strings.ReplaceAll(v, "'", "\\x27")
			fn := "name"
			if i == 1 {
				fn = "!name"
			}
			conditions = append(conditions, fn+"(regex: '"+v+"')")
		}
		p.groups = append(p.groups, model.Group{Name: s.Name, Enabled: true, Policy: policy, Mode: "uci", RawFilterDSL: strings.Join(conditions, " && ")})
		p.targets[s.Name] = true
	}
	if !p.targets["proxy"] {
		p.targets["proxy"] = true
		p.Native = true
		p.groups = append(p.groups, model.Group{Name: "proxy", Mode: "uci", Enabled: true, Policy: "min_moving_avg"})
	}
	for _, s := range sections {
		if s.Type != "routing_rule" {
			continue
		}
		p.Native = true
		if s.Enabled == "0" {
			continue
		}
		if !p.targets[s.Outbound] {
			warnings = append(warnings, "跳过 "+s.ID+"：出口未启用或不存在 "+s.Outbound)
			continue
		}
		if s.Match == "" || strings.ContainsAny(s.Match, "\n\r{}#") || strings.Contains(s.Match, "->") {
			return nil, nil, fmt.Errorf("规则 %s 匹配条件无效", s.ID)
		}
		p.rules = append(p.rules, model.RoutingRule{Enabled: true, RawExpr: s.Match, Outbound: s.Outbound})
	}
	return p, warnings, nil
}

const ipv4TCPProbe = "http://cp.cloudflare.com,1.1.1.1"
const ipv4UDPProbe = "dns.google:53,8.8.8.8"

func (p *UCIPolicy) dnsPreference() int {
	if !p.Proxy && p.Mode == "ipv4_only" {
		return 4
	}
	return 0
}

func ipv4Probe(raw, fallback string) string {
	parts := strings.Split(raw, ",")
	if strings.TrimSpace(parts[0]) == "" {
		return fallback
	}
	endpoint := strings.TrimSpace(parts[0])
	u, err := url.Parse(endpoint)
	if !strings.Contains(endpoint, "://") {
		u, err = url.Parse("udp://" + endpoint)
	}
	if err != nil {
		return fallback
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if ip.Is6() {
		return fallback
	}
	keep := []string{endpoint}
	for _, v := range parts[1:] {
		if addr, e := netip.ParseAddr(strings.TrimSpace(v)); e == nil && addr.Is4() {
			keep = append(keep, addr.String())
		}
	}
	if len(keep) == 1 && !ip.Is4() {
		return fallback
	}
	return strings.Join(keep, ",")
}

// Render always derives the effective configuration from an untouched panel draft.
func (p *UCIPolicy) Render(st model.AppState) string { return p.render(st, false) }

func (p *UCIPolicy) render(st model.AppState, legacyOrder bool) string {
	if p == nil {
		return RenderConfig(st)
	}
	if p.Native {
		st.DirectWithoutNodes = false
		st.Groups = p.groups
		rt := st.Routing
		rt.Fallback = "proxy"
		if rt.Mode == "dsl" && strings.TrimSpace(rt.RawDSL) != "" {
			var lines []string
			for _, rule := range p.rules {
				lines = append(lines, RenderRoutingRuleExpr(rule))
			}
			for _, line := range strings.Split(unwrapBlockBody(rt.RawDSL, "routing"), "\n") {
				clean := strings.TrimSpace(stripInlineComment(line))
				if strings.HasPrefix(clean, "fallback:") {
					continue
				}
				if _, target, ok := strings.Cut(clean, "->"); ok && !p.targets[strings.TrimSpace(target)] {
					continue
				}
				lines = append(lines, line)
			}
			rt.RawDSL = strings.Join(append(lines, "fallback: proxy"), "\n")
		} else {
			rt.Rules = append([]model.RoutingRule(nil), p.rules...)
			for _, rule := range st.Routing.Rules {
				if p.targets[rule.Outbound] {
					rt.Rules = append(rt.Rules, rule)
				}
			}
		}
		st.Routing = rt
	}
	st = runtimeState(st)
	if !p.Proxy {
		st.Global.TcpCheckUrl = ipv4Probe(st.Global.TcpCheckUrl, ipv4TCPProbe)
		st.Global.UdpCheckDns = ipv4Probe(st.Global.UdpCheckDns, ipv4UDPProbe)
		st.Groups = append([]model.Group(nil), st.Groups...)
		for i := range st.Groups {
			g := &st.Groups[i]
			if g.TcpCheckUrl != "" {
				g.TcpCheckUrl = ipv4Probe(g.TcpCheckUrl, ipv4TCPProbe)
			}
			if g.UdpCheckDns != "" {
				g.UdpCheckDns = ipv4Probe(g.UdpCheckDns, ipv4UDPProbe)
			}
		}
	}
	st.DNS.IpVersionPrefer = p.dnsPreference()
	return renderConfig(st, p, legacyOrder)
}

// Locate unquoted DSL tokens without rewriting cache options, comments or response routing.
var dnsToken = regexp.MustCompile(`(?m)#[^\n]*|'[^'\n]*'|"[^"\n]*"|[\w]+|[{}:]`)

var dnsAdReject = regexp.MustCompile(`(?m)^[ \t]*qname\(\s*geosite:\s*category-ads-all\s*\)\s*->\s*reject[ \t]*(?:#[^\n]*)?\r?$`)

func (p *UCIPolicy) dnsDSL(raw string, legacyOrder bool) string {
	type edit struct {
		start, end int
		text       string
	}
	var edits []edit
	tokens := dnsToken.FindAllStringIndex(raw, -1)
	var stack []string
	last := ""
	routing, request, requestEnd := -1, -1, -1
	for i, pos := range tokens {
		t := raw[pos[0]:pos[1]]
		if strings.HasPrefix(t, "#") {
			continue
		}
		switch t {
		case "{":
			if len(stack) == 0 && last == "routing" {
				routing = pos[1]
			}
			if len(stack) == 1 && stack[0] == "routing" && last == "request" {
				request = pos[1]
			}
			stack = append(stack, last)
		case "}":
			if len(stack) == 2 && stack[0] == "routing" && stack[1] == "request" {
				requestEnd = pos[0]
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case "ipversion_prefer":
			if len(stack) == 0 && i+2 < len(tokens) && raw[tokens[i+1][0]:tokens[i+1][1]] == ":" {
				edits = append(edits, edit{pos[0], tokens[i+2][1], ""})
			}
		}
		last = t
	}
	if !p.Proxy && p.Mode == "cn_direct_block_foreign_aaaa" {
		switch {
		case request >= 0:
			prefix := "\n            "
			if !legacyOrder && requestEnd > request {
				if loc := dnsAdReject.FindStringIndex(raw[request:requestEnd]); loc != nil {
					start, end := request+loc[0], request+loc[1]
					prefix += strings.TrimSpace(raw[start:end]) + "\n            "
					edits = append(edits, edit{start, end, ""})
				}
			}
			edits = append(edits, edit{request, request, prefix + aaaaRule + "\n"})
		case routing >= 0:
			edits = append(edits, edit{routing, routing, "\n        request {\n            " + aaaaRule + "\n        }\n"})
		default:
			raw += "\nrouting {\n    request {\n        " + aaaaRule + "\n    }\n}\n"
		}
	}
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	for _, e := range edits {
		raw = raw[:e.start] + e.text + raw[e.end:]
	}
	if !p.Proxy && p.Mode == "ipv4_only" {
		raw = "ipversion_prefer: 4\n" + raw
	}
	return raw
}
