package ruleset

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestProviderFormats(t *testing.T) {
	const source = "\ufeffpayload:\n" + `# comment
; ignored
// ignored
  - '+.Example.COM'
  - "*.example.com"
  - .example.com
  - DOMAIN-SUFFIX,example.com
  - HOST-SUFFIX,api.example
  - full:host.example
  - DOMAIN,host.example
  - HOST,host.example,Proxy
  - DOMAIN-KEYWORD,word
  - HOST-KEYWORD,word,Policy
  - keyword:word
  - regexp:^test[0-9]+$
  - DOMAIN-REGEX,^test[0-9]+$
  - DOMAIN-REGEX,[
  - suffix:example.com
  - domain:example.com
  - openai.com
  - IP-CIDR,192.0.2.129/24,no-resolve
  - 192.0.2.1/24
  - IP6-CIDR,2001:db8:1::1/48,policy
  - IP-CIDR6,2001:db8::9
  - 1.1.1.1
  - 2001:db8::9
  - PROCESS-NAME,test
  - DST-PORT,443
  - GEOIP,CN
  - invalid domain
`
	for _, format := range []string{"auto", "clash", "domain", "ipcidr"} {
		r, e := Parse(strings.NewReader(source), format)
		if e != nil {
			t.Fatal(e)
		}
		if format != "ipcidr" {
			want := []DomainRule{{Plain, "word"}, {Regex, "^test[0-9]+$"}, {Suffix, "api.example"}, {Suffix, "example.com"}, {Suffix, "openai.com"}, {Full, "host.example"}}
			if !slices.Equal(r.Domains, want) {
				t.Errorf("%s: domains %v", format, r.Domains)
			}
		} else if len(r.Domains) != 0 {
			t.Fatal(r.Domains)
		}
		if format != "domain" {
			var ips []string
			for _, p := range r.CIDRs {
				ips = append(ips, p.String())
			}
			if !slices.Equal(ips, []string{"1.1.1.1/32", "192.0.2.0/24", "2001:db8::9/128", "2001:db8:1::/48"}) {
				t.Fatal(ips)
			}
		} else if len(r.CIDRs) != 0 {
			t.Fatal(r.CIDRs)
		}
		if format == "auto" && r.Skipped != 5 {
			t.Fatal(r.Skipped)
		}
	}
	if _, err := Parse(strings.NewReader(strings.Repeat("#\n", MaxBytes/2+1)), "auto"); err == nil {
		t.Fatal("oversized source accepted")
	}
}

type wireField struct {
	number int
	value  uint64
	data   []byte
}

func decodeWire(t *testing.T, b []byte) (out []wireField) {
	t.Helper()
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			t.Fatal("bad key")
		}
		b = b[n:]
		v, n := binary.Uvarint(b)
		if n <= 0 {
			t.Fatal("bad value")
		}
		b = b[n:]
		f := wireField{number: int(key >> 3)}
		switch key & 7 {
		case 0:
			f.value = v
		case 2:
			if v > uint64(len(b)) {
				t.Fatal("bad size")
			}
			f.data = b[:v]
			b = b[v:]
		default:
			t.Fatal("unexpected wire type")
		}
		out = append(out, f)
	}
	return
}
func TestV2RayWireRoundTrip(t *testing.T) {
	input := Result{Domains: []DomainRule{{Plain, "keyword"}, {Regex, "a+"}, {Suffix, "example.com"}, {Full, "one.example.com"}}, CIDRs: []netip.Prefix{netip.MustParsePrefix("192.0.2.91/24"), netip.MustParsePrefix("2409::1/64")}}
	var domains, ips bytes.Buffer
	if err := WriteBodies(input, &domains, &ips); err != nil {
		t.Fatal(err)
	}
	for i, b := range []*bytes.Buffer{&domains, &ips} {
		var list bytes.Buffer
		if err := WriteEntry(&list, "a_test", b, int64(b.Len())); err != nil {
			t.Fatal(err)
		}
		entries := decodeWire(t, list.Bytes())
		if len(entries) != 1 || entries[0].number != 1 {
			t.Fatal(entries)
		}
		fields := decodeWire(t, entries[0].data)
		if fields[0].number != 1 || string(fields[0].data) != "A_TEST" {
			t.Fatal(fields)
		}
		var got Result
		for _, f := range fields[1:] {
			if f.number != 2 {
				t.Fatal(f)
			}
			inner := decodeWire(t, f.data)
			if len(inner) != 2 || inner[0].number != 1 || inner[1].number != 2 {
				t.Fatal(inner)
			}
			if i == 0 {
				got.Domains = append(got.Domains, DomainRule{int(inner[0].value), string(inner[1].data)})
			} else {
				a, ok := netip.AddrFromSlice(inner[0].data)
				if !ok {
					t.Fatal("IP bytes")
				}
				got.CIDRs = append(got.CIDRs, netip.PrefixFrom(a, int(inner[1].value)))
			}
		}
		if i == 0 && !reflect.DeepEqual(got.Domains, input.Domains) {
			t.Fatal(got)
		}
		if i == 1 && !slices.Equal(got.CIDRs, []netip.Prefix{input.CIDRs[0].Masked(), input.CIDRs[1].Masked()}) {
			t.Fatal(got)
		}
	}
}

func TestRegexCommasAndQuotes(t *testing.T) {
	list := `payload:
  - 'DOMAIN-REGEX,^[a-z]{2,5}\.example$,Proxy'
  - 'regexp:^one #two$'
  - DOMAIN-REGEX,"^one,two$",Policy
  - DOMAIN-REGEX,[invalid,no-resolve
`
	r, e := Parse(strings.NewReader(list), "auto")
	if e != nil || r.Skipped != 1 || !slices.Equal(r.Domains, []DomainRule{{Regex, `^[a-z]{2,5}\.example$`}, {Regex, "^one #two$"}, {Regex, "^one,two$"}}) {
		t.Fatal(r, e)
	}
}
