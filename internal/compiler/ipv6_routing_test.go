package compiler

import (
	"reflect"
	"strings"
	"testing"

	"daed-next/internal/model"
)

func TestManagedConfigRoundTrip(t *testing.T) {
	for _, mode := range []string{"cn_direct_block_foreign_aaaa", "ipv4_only", "direct_all"} {
		t.Run(mode, func(t *testing.T) {
			p := &UCIPolicy{Mode: mode}
			st := model.ProductionDefaults()
			st.IPv6Mode = mode
			for _, withNodes := range []bool{false, true} {
				if withNodes {
					st.Nodes = []model.Node{{ID: "one", Tag: "one", Enabled: true, URI: "trojan://test@192.0.2.1:443#one"}}
				}
				config := strings.Replace(p.Render(st), "log_level: warn", "log_level: info", 1)
				got, err := ParseConfigDAE(config, st)
				if err != nil {
					t.Fatal(err)
				}
				if got.Global.LogLevel != "info" || !reflect.DeepEqual(got.DNS, st.DNS) || !reflect.DeepEqual(got.Routing, st.Routing) {
					t.Fatalf("with nodes = %v: editing log level changed the stored DNS or routing template", withNodes)
				}
				rendered := p.Render(got)
				if strings.Count(rendered, ipv6Direct) != 1 || strings.Count(rendered, aaaaRule) != strings.Count(config, aaaaRule) {
					t.Fatal("managed rules duplicated on reimport")
				}
			}
		})
	}
}

func TestManagedPlaceholderBeforePolicyLoad(t *testing.T) {
	st := model.ProductionDefaults()
	p := &UCIPolicy{Mode: "cn_direct_block_foreign_aaaa"}
	cfg := p.Render(st)
	got, err := ParseConfigDAE(strings.Replace(cfg, st.DNS.Bind, "127.0.0.1:15354", 1), st)
	if err != nil || got.DNS.Bind != "127.0.0.1:15354" || len(got.DNS.Upstreams) != len(st.DNS.Upstreams) ||
		!reflect.DeepEqual(got.Routing, st.Routing) {
		t.Fatalf("editing a placeholder bind lost the stored template: %v", err)
	}
	const custom = "udp://192.0.2.2:53"
	got, err = ParseConfigDAE(strings.Replace(cfg, "udp://223.5.5.5:53", custom, 1), st)
	if err != nil || len(got.DNS.Upstreams) != 1 || got.DNS.Upstreams[0].URL != custom {
		t.Fatalf("discarded an explicitly edited upstream: %v", err)
	}
}

func TestManagedConfigPreservesExplicitRules(t *testing.T) {
	st := model.DefaultState()
	st.IPv6Mode = "cn_direct_block_foreign_aaaa"
	p := &UCIPolicy{Mode: st.IPv6Mode}
	cfg := strings.Replace(p.Render(st), aaaaRule, aaaaRule+"\n            # custom DNS\n            "+aaaaRule, 1)
	cfg = strings.Replace(cfg, ipv6Direct, "# custom route\n    "+ipv6Direct+"\n    "+ipv6Direct, 1)
	got, err := ParseConfigDAE(cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	p.Proxy = true
	out := p.Render(got)
	if strings.Count(out, aaaaRule) != 1 || strings.Count(out, ipv6Direct) != 1 ||
		!strings.Contains(out, "# custom DNS") || !strings.Contains(out, "# custom route") {
		t.Fatal("policy rules leaked into state or explicit user rules were discarded")
	}
	// A standalone import carries no evidence of managed rules.
	raw := `dns {
    upstream { local: 'udp://192.0.2.1:53' }
    routing {
        request {
            ` + aaaaRule + `
            fallback: local
        }
    }
}
routing {
    ` + ipv6Direct + `
    fallback: direct
}`
	got, err = ParseConfigDAE(raw, st)
	if err != nil || len(got.DNS.RequestRules) != 1 || len(got.Routing.Rules) != 1 {
		t.Fatalf("lost explicit user rules on standalone import: %v", err)
	}
}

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

func TestFallbackEditDoesNotMoveUserIPv6RulesOrStackGuards(t *testing.T) {
	st := model.DefaultState()
	st.IPv6Mode = "direct_all"
	st.Routing = model.RoutingConfig{Mode: "visual", Fallback: "proxy", Rules: []model.RoutingRule{
		{Enabled: true, RawExpr: "ipversion(6)", Outbound: "direct"},
		{Enabled: true, RawExpr: "domain(full:example.test)", Outbound: "proxy"},
		{Enabled: true, RawExpr: "domain(full:example.test)", Outbound: "block"},
		{Enabled: true, RawExpr: "ipversion(4) && domain(full:own.test)", Outbound: "proxy"},
	}}
	p := &UCIPolicy{Mode: st.IPv6Mode}
	edited := strings.Replace(p.Render(st), "fallback: proxy", "fallback: direct", 1)
	got, err := ParseConfigDAE(edited, st)
	if err != nil || got.Routing.Fallback != "direct" || p.Render(got) != edited {
		t.Fatalf("a fallback edit changed managed rule order or guards: %v\n%s", err, p.Render(got))
	}
	p.Proxy = true
	out := p.Render(got)
	if !strings.Contains(out, "\n    "+ipv6Direct+"\n    domain(full:example.test) -> proxy") ||
		!strings.Contains(out, "ipversion(4) && domain(full:own.test) -> proxy") {
		t.Fatal("explicit rule lost or automatic guard persisted")
	}
}

func TestGeneratedConfigOnlyReparsesEditedBlocks(t *testing.T) {
	for _, mode := range []string{"", "direct_all", "ipv4_only"} {
		t.Run("mode_"+mode, func(t *testing.T) {
			st := model.DefaultState()
			st.IPv6Mode = mode
			var p *UCIPolicy
			if mode != "" {
				p = &UCIPolicy{Mode: mode}
			}
			st.Groups[0].CheckInterval = "120s"
			st.Groups[1].Enabled = false
			st.DNS.Mode = "dsl"
			st.DNS.RawDSL = "cache_size: 2048\nupstream { local: 'udp://192.0.2.1:53' }\nrouting { request { fallback: local } }"
			st.Routing.Mode = "dsl"
			st.Routing.RawDSL = "# keep this custom comment\n" + ipv6Direct + "\nfallback: proxy"
			st.Global.TcpCheckUrl = "http://example.test,192.0.2.1,2001:db8::1"
			st.Global.UdpCheckDns = "example.test:53,192.0.2.1,2001:db8::1"
			cfg := strings.Replace(p.Render(st), "log_level: "+st.Global.LogLevel, "log_level: debug", 1)
			got, err := ParseConfigDAE(strings.ReplaceAll(cfg, "\n", "\r\n"), st)
			if err != nil || got.Global.LogLevel != "debug" {
				t.Fatalf("failed to apply the log level: %v", err)
			}
			if !reflect.DeepEqual(got.Groups, st.Clone().Groups) {
				t.Error("filter settings or disabled groups lost when only editing log level")
			}
			if !reflect.DeepEqual(got.DNS, st.DNS) || !reflect.DeepEqual(got.Routing, st.Routing) {
				t.Error("unchanged native DSL was converted to visual mode")
			}
			if got.Global.TcpCheckUrl != st.Global.TcpCheckUrl || got.Global.UdpCheckDns != st.Global.UdpCheckDns {
				t.Error("IPv4 runtime probes replaced the original dual-stack probes")
			}
			edited := strings.Replace(p.Render(st), "check_interval: 120s", "check_interval: 180s", 1)
			got, err = ParseConfigDAE(edited, st)
			if err != nil || got.Groups[0].CheckInterval != "180s" {
				t.Fatalf("ignored explicitly edited group: %v", err)
			}
		})
	}
}

func TestEditedDNSDoesNotAdoptManagedAddressPreference(t *testing.T) {
	for _, mode := range []string{"direct_all", "ipv4_only"} {
		st := model.ProductionDefaults()
		st.IPv6Mode = mode
		st.DNS.IpVersionPrefer = 6
		p := &UCIPolicy{Mode: mode}
		for _, withNodes := range []bool{false, true} {
			if withNodes {
				st.Nodes = []model.Node{{ID: "one", Tag: "one", Enabled: true, URI: "trojan://test@192.0.2.1:443#one"}}
			}
			edited := strings.Replace(p.Render(st), st.DNS.Bind, "127.0.0.1:15354", 1)
			got, err := ParseConfigDAE(edited, st)
			if err != nil || got.DNS.Bind != "127.0.0.1:15354" || got.DNS.IpVersionPrefer != 6 || len(got.DNS.Upstreams) != len(st.DNS.Upstreams) {
				t.Errorf("mode = %s, with nodes = %v: edited bind lost draft preference or template, got preference %d, err %v", mode, withNodes, got.DNS.IpVersionPrefer, err)
			}
		}
	}
}

func TestDuplicateDisabledGuardsRoundTrip(t *testing.T) {
	st := model.DefaultState()
	st.IPv6Mode = "direct_all"
	st.Routing = model.RoutingConfig{Mode: "visual", Fallback: "proxy", Rules: []model.RoutingRule{
		{Enabled: false, RawExpr: "domain(full:example.test)", Outbound: "proxy"},
		{Enabled: true, RawExpr: "domain(full:example.test)", Outbound: "proxy"},
		{Enabled: true, RawExpr: "domain(full:block.test)", Outbound: "block"},
	}}
	p := &UCIPolicy{Mode: st.IPv6Mode}
	edited := strings.Replace(p.Render(st), "fallback: proxy", "fallback: direct", 1)
	got, err := ParseConfigDAE(edited, st)
	if err != nil || p.Render(got) != edited {
		t.Fatalf("disabled and enabled copies of a rule stacked IPv4 guards: %v", err)
	}
	p.Proxy = true
	if strings.Contains(p.Render(got), "ipversion(4) &&") {
		t.Fatal("automatic IPv4 guard persisted")
	}
}

func TestDNSChangePreservesManualAliasAndPin(t *testing.T) {
	st := model.DefaultState()
	st.Nodes = []model.Node{{ID: "manual-id", Tag: "JP / Tokyo", Name: "home", Enabled: true, URI: "trojan://demo@192.0.2.1:443#manual"}}
	st.Groups = []model.Group{{ID: "proxy-id", Name: "proxy", Mode: "smart", Policy: "fixed", PinnedNodeID: st.Nodes[0].ID, PinnedNodeTag: st.Nodes[0].Tag, Enabled: true}}
	st.Routing.Rules = nil
	const oldURL = "udp://223.5.5.5:53"
	const newURL = "udp://192.0.2.3:53"
	edited := strings.Replace(RenderConfig(st), oldURL, newURL, 1)
	got, err := ParseConfigDAE(edited, st)
	if err != nil || got.DNS.Upstreams[0].URL != newURL || !reflect.DeepEqual(got.Nodes, st.Nodes) || ValidateOutbounds(got) != nil {
		t.Fatalf("changed manual identity or pin after a DNS edit: %v", err)
	}
	changedNode := strings.Replace(RenderConfig(st), "192.0.2.1:443", "192.0.2.2:443", 1)
	got, err = ParseConfigDAE(changedNode, st)
	if err != nil || len(got.Nodes) != 1 || got.Nodes[0].Address != "192.0.2.2" || ValidateOutbounds(got) != nil {
		t.Fatalf("ignored an edited manual node: %v", err)
	}
}
