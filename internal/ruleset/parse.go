// Package ruleset converts line-oriented rule providers to dae geodata.
package ruleset

import (
	"bufio"
	"cmp"
	"errors"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxBytes = 10 << 20
const (
	Plain = iota
	Regex
	Suffix
	Full
)

type DomainRule struct {
	Type  int
	Value string
}
type Result struct {
	Domains []DomainRule
	CIDRs   []netip.Prefix
	Skipped int
}

func ValidFormat(f string) bool { return f == "auto" || f == "clash" || f == "domain" || f == "ipcidr" }

func hostname(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func domain(kind int, value string) (d DomainRule, ok bool) {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return
	}
	switch kind {
	case Full, Suffix:
		value = strings.ToLower(strings.TrimSuffix(value, "."))
		if !hostname(value) {
			return
		}
	case Regex:
		if _, err := regexp.Compile(value); err != nil {
			return
		}
	}
	return DomainRule{kind, value}, true
}
func prefix(value string) netip.Prefix {
	if ip, e := netip.ParseAddr(value); e == nil && ip.Zone() == "" {
		return netip.PrefixFrom(ip, ip.BitLen())
	}
	p, _ := netip.ParsePrefix(value)
	return p.Masked()
}

// A comma in a quantifier, character class or group belongs to the regex.
func regexArgument(tail string) string {
	tail = strings.TrimSpace(tail)
	var quote rune
	depth := 0
	escaped := false
	for i, c := range tail {
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				return tail[1:i]
			}
			continue
		}
		if i == 0 && (c == '\'' || c == '"') {
			quote = c
			continue
		}
		switch c {
		case '[', '{', '(':
			depth++
		case ']', '}', ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				return strings.TrimSpace(tail[:i])
			}
		}
	}
	return tail
}

func parseLine(s string) (DomainRule, netip.Prefix, bool) {
	var empty netip.Prefix
	// Prefix forms may contain commas in regular expressions.
	if key, val, ok := strings.Cut(s, ":"); ok {
		var k int
		switch strings.ToLower(key) {
		case "regexp":
			k = Regex
		case "keyword":
			k = Plain
		case "full":
			k = Full
		case "suffix", "domain":
			k = Suffix
		default:
			k = -1
		}
		if k >= 0 {
			d, ok := domain(k, val)
			return d, empty, ok
		}
	}
	if key, tail, ok := strings.Cut(s, ","); ok {
		val, _, _ := strings.Cut(tail, ",")
		val = strings.TrimSpace(val)
		var k int
		switch strings.ToUpper(strings.TrimSpace(key)) {
		case "DOMAIN", "HOST":
			k = Full
		case "DOMAIN-SUFFIX", "HOST-SUFFIX":
			k = Suffix
		case "DOMAIN-KEYWORD", "HOST-KEYWORD":
			k = Plain
		case "DOMAIN-REGEX":
			k = Regex
			val = regexArgument(tail)
		case "IP-CIDR", "IP-CIDR6", "IP6-CIDR":
			p := prefix(val)
			return DomainRule{}, p, p.IsValid()
		default:
			return DomainRule{}, empty, false
		}
		d, ok := domain(k, val)
		return d, empty, ok
	}
	if p := prefix(s); p.IsValid() {
		return DomainRule{}, p, true
	}
	for _, pre := range []string{"+.", "*.", "."} {
		if strings.HasPrefix(s, pre) {
			s = s[len(pre):]
			break
		}
	}
	d, ok := domain(Suffix, s)
	return d, empty, ok
}
func Parse(r io.Reader, format string) (Result, error) {
	var result Result
	if !ValidFormat(format) {
		return result, errors.New("未知规则集格式")
	}
	limited := &io.LimitedReader{R: r, N: MaxBytes + 1}
	scan := bufio.NewScanner(limited)
	domains := map[DomainRule]bool{}
	ips := map[netip.Prefix]bool{}
	for scan.Scan() {
		s := strings.TrimSpace(strings.TrimPrefix(scan.Text(), "\ufeff"))
		if s == "" || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, ";") {
			continue
		}
		if strings.HasPrefix(s, "- ") {
			s = strings.TrimSpace(s[2:])
		}
		if before, _, ok := strings.Cut(s, " #"); ok && (len(s) == 0 || s[0] != '\'' && s[0] != '"' || strings.HasSuffix(before, string(s[0]))) {
			s = strings.TrimSpace(before)
		}
		if s == "payload:" {
			continue
		}
		if len(s) > 1 && (s[0] == '\'' || s[0] == '"') && s[len(s)-1] == s[0] {
			s = s[1 : len(s)-1]
		}
		d, p, ok := parseLine(s)
		switch {
		case ok && p.IsValid() && format != "domain":
			ips[p] = true
		case ok && d.Value != "" && format != "ipcidr":
			domains[d] = true
		default:
			result.Skipped++
		}
		if len(domains) > 200000 || len(ips) > 100000 {
			return Result{}, errors.New("规则集条目超过上限")
		}
	}
	if err := scan.Err(); err != nil {
		return Result{}, err
	}
	if limited.N == 0 {
		return Result{}, errors.New("规则集超过 10 MiB")
	}
	for d := range domains {
		result.Domains = append(result.Domains, d)
	}
	for p := range ips {
		result.CIDRs = append(result.CIDRs, p)
	}
	slices.SortFunc(result.Domains, func(a, b DomainRule) int {
		if a.Type != b.Type {
			return cmp.Compare(a.Type, b.Type)
		}
		return strings.Compare(a.Value, b.Value)
	})
	slices.SortFunc(result.CIDRs, func(a, b netip.Prefix) int {
		if n := a.Addr().Compare(b.Addr()); n != 0 {
			return n
		}
		return cmp.Compare(a.Bits(), b.Bits())
	})
	return result, nil
}
