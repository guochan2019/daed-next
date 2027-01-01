package compiler

import "testing"

func TestRoutingTrace(t *testing.T) {
	input := TraceInput{Domain: "DOCS.example.test.", Destination: "2001:db8::1", Source: "192.168.1.3", Port: 443, SourcePort: 2170, Protocol: "tcp", MAC: "11:22:33:44:55:66"}
	for _, c := range []struct{ expr, want string }{
		{"domain(suffix:example.test) && l4proto(tcp) && !dport(80)", "block"},
		{"dip('2001:db8::/32') && sport(2000-3000) && ipversion(6)", "block"},
		{"sip(192.168.1.3) && mac(11:22:33:44:55:66)", "block"},
		{"domain(suffix:ample.test)", "direct"},
		{"!domain(geosite:cn)", ""},
		{"domain(geosite:cn, full:docs.example.test)", "block"},
		{"domain(geosite:cn) && l4proto(udp)", "direct"},
		{"custom(any)", ""},
		{"dport(80)", "direct"},
		{"pname(daestudio-probe)", "direct"},
	} {
		config := "routing {\n  # [Disabled] domain(keyword:test) -> block\n  " + c.expr + " -> block\n  fallback: direct\n}\n"
		result, err := TraceRouting(config, input, nil)
		if err != nil || result.Outbound != c.want || result.Uncertain != (c.want == "") || result.Rows[0].Line != 3 {
			t.Errorf("%s -> %+v %v", c.expr, result, err)
		}
	}
}
func TestTraceGeodataAndInvalidInput(t *testing.T) {
	cfg := "routing {\n domain(geosite:cn) -> direct\n fallback: proxy\n}"
	q := TraceInput{Domain: "example.test", Protocol: "udp"}
	tr, err := TraceRouting(cfg, q, func(kind, code, value string) (bool, bool) {
		return kind == "geosite" && code == "cn" && value == q.Domain, true
	})
	if err != nil || tr.Outbound != "direct" {
		t.Fatal(tr, err)
	}
	for _, bad := range []TraceInput{{}, {Domain: "a/b", Protocol: "udp"}, {Destination: "127.0.0.500", Protocol: "tcp"}, {Domain: "example.test", Port: 65536, Protocol: "tcp"}} {
		if _, e := TraceRouting(cfg, bad, nil); e == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
