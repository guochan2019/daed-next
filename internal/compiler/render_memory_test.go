package compiler

import (
	"fmt"
	"strings"
	"testing"

	"daed-next/internal/model"
)

// Two subscriptions with overlapping regions exercise both simple and
// compound alias lists. Every group is referenced and must be validated.
func largeRenderFixture() model.AppState {
	st := model.AppState{
		Subscriptions:      []model.Subscription{{ID: "a", Tag: "sub_a", Enabled: true}, {ID: "b", Tag: "sub_b", Enabled: true}},
		DNS:                model.DNSConfig{Upstreams: []model.DNSUpstream{{Tag: "local", URL: "udp://223.5.5.5:53"}}},
		DirectWithoutNodes: true,
	}
	for i := 0; i < 1000; i++ {
		tag := fmt.Sprintf("edge_%04d", i)
		host := fmt.Sprintf("edge-%d.example.test", i)
		st.Nodes = append(st.Nodes, model.Node{ID: tag, Name: "Edge " + tag, Tag: tag, Address: host, URI: "trojan://demo@" + host + ":443#" + tag, Enabled: true, SubID: []string{"a", "b"}[i%2], Region: []string{"JP", "SG", "HK"}[i%3]})
	}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("group_%d", i)
		var f model.GroupFilterRule
		if i > 0 {
			f.Regions = []string{[]string{"JP", "SG", "HK"}[i%3]}
		}
		if i >= 3 {
			f.SubIDs = []string{"a"}
		}
		st.Groups = append(st.Groups, model.Group{Name: name, Enabled: true, Filter: f, Policy: "min_moving_avg"})
		st.Routing.Rules = append(st.Routing.Rules, model.RoutingRule{RawExpr: fmt.Sprintf("dport(%d)", 100+i), Enabled: true, Outbound: name})
	}
	return st
}

func BenchmarkLargeRender(b *testing.B) {
	st := largeRenderFixture()
	b.ReportAllocs()
	for b.Loop() {
		RenderConfig(st)
	}
}

func BenchmarkLargeValidation(b *testing.B) {
	st := largeRenderFixture()
	b.ReportAllocs()
	for b.Loop() {
		if err := ValidateOutbounds(st); err != nil {
			b.Fatal(err)
		}
	}
}

func TestLargeGroupAliases(t *testing.T) {
	st := largeRenderFixture()
	cfg := RenderConfig(st)
	if !strings.Contains(cfg, "filter: name(edge_0000, edge_0002, edge_0004,") || !strings.Contains(cfg, "edge_0998) && name(edge_0000, edge_0003, edge_0006,") || strings.Count(cfg, "full:edge-999.example.test") != 2 {
		t.Fatal("missing compound filter or automatic domain rule")
	}
	st.Groups[3].Policy = "fixed"
	st.Groups[3].FixedIndex = 166
	if err := ValidateOutbounds(st); err != nil {
		t.Fatal(err)
	}
	st.Groups[3].FixedIndex++
	if err := ValidateOutbounds(st); err == nil {
		t.Fatal("accepted an invalid index past the 167th matching candidate")
	}
}

func TestEnabledPoolPreservesSourceAliasesAndIndependentCopies(t *testing.T) {
	st := model.AppState{
		Subscriptions: []model.Subscription{{ID: "s", Tag: "new", Enabled: true}, {ID: "off", Tag: "disabled"}},
		Nodes: []model.Node{
			{ID: "first", Tag: "node", URI: "test://a", Enabled: true, SubID: "s", SubTag: "old"},
			{ID: "off", Tag: "node", URI: "test://b", Enabled: true, SubID: "off"},
			{ID: "literal", Tag: "node_2", URI: "test://c", Enabled: true},
			{ID: "second", Tag: "node", URI: "test://d", Enabled: true, SubID: "s", SubTag: "old"},
			{ID: "third", Tag: "node_2", URI: "test://e", Enabled: true},
			{ID: "empty", Tag: "node", URI: " ", Enabled: true},
			{ID: "fourth", Tag: "node", URI: "test://f", Enabled: true, SubID: "s", SubTag: "old"},
		},
		Groups:  []model.Group{{Name: "proxy", Enabled: true, Filter: model.GroupFilterRule{SubTags: []string{"new"}}}},
		Routing: model.RoutingConfig{Fallback: "proxy"},
	}
	if err := ValidateOutbounds(st); err != nil {
		t.Fatal(err)
	}
	nodes := EnabledNodes(st)
	if len(nodes) != 5 || nodes[0].SubTag != "new" || nodes[1].ID != "literal" {
		t.Fatal(nodes)
	}
	if got := strings.Join(nodeAliases(nodes), ","); got != "node,node_2,node_3,node_2_2,node_4" {
		t.Fatal(got)
	}
	nodes[0].Tag = "changed"
	if st.Nodes[0].Tag != "node" || st.Nodes[0].SubTag != "old" {
		t.Fatal("source node mutated")
	}
	if cfg := RenderConfig(st); !strings.Contains(cfg, "filter: name(node, node_3, node_4)") {
		t.Fatal("compiled filter must use enabled subscription tags and alias order")
	}
	st.Groups[0].Filter.SubTags = []string{"old"}
	if ValidateOutbounds(st) == nil {
		t.Fatal("accepted a stale subscription tag")
	}
}
