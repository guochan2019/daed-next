package compiler

import (
	"strings"
	"testing"

	"daed-next/internal/model"
)

func TestIPv6BypassChecksAddressFamily(t *testing.T) {
	st := model.DefaultState()
	st.DirectWithoutNodes = false
	for _, mode := range []string{"cn_direct_block_foreign_aaaa", "ipv4_only", "direct_all"} {
		p := &UCIPolicy{Mode: mode}
		got := p.Render(st)
		if !strings.Contains(got, "\nrouting {\n    "+ProbeDirectRule+"\n") || strings.Count(got, ipv6Direct) != 1 || strings.Contains(got, "dip('::/0')") {
			t.Fatal("incorrect IPv6 bypass in", mode)
		}
		old := strings.Replace(strings.Replace(p.render(st, true), "    "+ProbeDirectRule+"\n", "", 1), "ipversion(6) -> direct", "dip('::/0') -> direct", 1)
		if fixed, ok := p.IPv6Upgrade(st, old); !ok || fixed != got {
			t.Fatal("previous generated configuration was not upgraded")
		}
		for _, file := range []string{old + "# custom\n", got} {
			if _, ok := p.IPv6Upgrade(st, file); ok {
				t.Fatal("unexpected migration")
			}
		}
		p.Proxy = true
		if strings.Contains(p.Render(st), "ipversion(6) -> direct") {
			t.Fatal("enabled IPv6 proxy was bypassed")
		}
	}
}

func TestVisualPolicyBeforeIPv6Bypass(t *testing.T) {
	st := model.DefaultState()
	st.DirectWithoutNodes = false
	st.Routing.Rules = nil
	add := func(expr, out string) {
		st.Routing.Rules = append(st.Routing.Rules, model.RoutingRule{RawExpr: expr, Enabled: true, Outbound: out})
	}
	add("domain(full:safe.example.com)", "direct")
	add("domain(full:ipv4.example.com)", "proxy")
	add("mac('02:11:22:33:44:55')", "proxy")
	add("dip(geoip:private, 224.0.0.0/3)", "direct")
	add("domain(geosite:private)", "direct")
	add("domain(geosite:category-ads-all)", "block")
	add("sip('192.168.1.2')", "direct")
	add("dport(443) && sip('fd00::10')", "proxy")
	add("domain(geosite:cn)", "direct")
	add("dip(geoip:cn)", "direct")
	st.DNS.RequestRules = []model.DNSRule{{Enabled: true, Expr: "qname(geosite:cn)", Target: "alidns"}, {Enabled: true, Expr: "qname(geosite:category-ads-all)", Target: "reject"}}
	p := &UCIPolicy{Mode: "cn_direct_block_foreign_aaaa"}
	got := p.Render(st)
	last := -1
	for _, pattern := range []string{"qname(geosite:category-ads-all) -> reject", aaaaRule, "qname(geosite:cn) -> alidns", ProbeDirectRule, "dip(geoip:private", "domain(geosite:private)", "domain(full:safe.example.com)", "ipversion(4) && domain(full:ipv4.example.com) -> proxy", "mac('02:11:22:33:44:55')", "domain(geosite:category-ads-all) -> block", "sip('192.168.1.2')", "dport(443) && sip('fd00::10')", ipv6Direct, "domain(geosite:cn)", "dip(geoip:cn)", "fallback: proxy"} {
		pos := strings.Index(got, pattern)
		if pos <= last || strings.Count(got, pattern) != 1 {
			t.Fatalf("missing, duplicated or misplaced %s\n%s", pattern, got)
		}
		last = pos
	}
	if updated, ok := p.IPv6Upgrade(st, p.render(st, true)); !ok || updated != got {
		t.Fatal("failed migration from v2.0.5")
	}
	p.Proxy = true
	if strings.Contains(p.Render(st), ipv6Direct) || strings.Contains(p.Render(st), aaaaRule) {
		t.Fatal("unexpected automatic IPv6 policy")
	}
}

func TestProbeRuleInsideTopLevelRoutingOnly(t *testing.T) {
	for input, want := range map[string]bool{
		"# test\r\nrouting {\r\n # comment\r\n\tpname(daestudio-probe)  -> must_direct # ok\r\n}": true,
		"dns { routing {\n" + ProbeDirectRule + "\n} }\nrouting {\n# " + ProbeDirectRule + "\n}":  false,
		"routing {\npname(daestudio-probe) -> direct\n}":                                          false,
	} {
		if HasProbeDirectRule(input) != want {
			t.Errorf("wrong probe match %q", input)
		}
	}
}

func TestDNSAdRejectPrecedesManagedAAAAInDSL(t *testing.T) {
	p := UCIPolicy{Mode: "cn_direct_block_foreign_aaaa"}
	const ads = "qname(geosite:category-ads-all) -> reject"
	raw := "routing {\n request {\n # keep\n  " + ads + " # ads\n fallback: alidns\n }\n response {\n fallback: accept\n }\n}"
	got := p.dnsDSL(raw, false)
	if strings.Count(got, ads) != 1 || strings.Index(got, ads) >= strings.Index(got, aaaaRule) || !strings.Contains(got, "# keep") || !strings.Contains(got, "fallback: accept") {
		t.Fatal(got)
	}
}

func TestNodeAliasNamesFollowEnabledOrder(t *testing.T) {
	st := model.AppState{Nodes: []model.Node{
		{Enabled: true, Tag: "hk", Name: "香港", URI: "test://one"},
		{Enabled: true, Tag: "hk", SubID: "gone", Name: "disabled", URI: "test://two"},
		{Enabled: true, Tag: "hk", URI: "test://three"},
	}}
	names := NodeAliasNames(st)
	if len(names) != 2 || names["hk"] != "香港" || names["hk_2"] != "hk" {
		t.Fatal(names)
	}
}
