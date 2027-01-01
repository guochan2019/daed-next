package daemon

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"daed-next/internal/compiler"
)

// Only index record offsets, then read the requested lists. A request pins
// its file descriptors, so atomic geodata upgrades cannot mix two revisions.
type geoRecord struct {
	pos  int64
	size int
}
type traceFile struct {
	file  *os.File
	codes map[string]geoRecord
}

func openTraceFile(path string, wanted map[string]bool) *traceFile {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > geoMaxSize {
		f.Close()
		return nil
	}
	index := make(map[string]geoRecord)
	var header [160]byte
	for off := int64(0); off < info.Size(); {
		n, e := f.ReadAt(header[:], off)
		if (e != nil && e != io.EOF) || n < 4 || header[0] != 10 || len(index) >= 16384 {
			f.Close()
			return nil
		}
		size, k := binary.Uvarint(header[1:n])
		start := 1 + k
		if k <= 0 || size > geoMaxSize || size < 2 || start+2 > n || header[start] != 10 {
			f.Close()
			return nil
		}
		length := int(header[start+1])
		pos := off + int64(start)
		if length == 0 || length > 127 || start+2+length > n || length+2 > int(size) || pos+int64(size) > info.Size() {
			f.Close()
			return nil
		}
		// Only allocate index keys for tags referenced by the draft.
		label := header[start+2 : start+2+length]
		for i, c := range label {
			if c >= 'A' && c <= 'Z' {
				label[i] += 'a' - 'A'
			}
		}
		off = pos + int64(size)
		if !wanted[string(label)] {
			continue
		}
		code := string(label)
		if _, dup := index[code]; dup {
			f.Close()
			return nil
		}
		index[code] = geoRecord{pos, int(size)}
	}
	return &traceFile{f, index}
}

// V2Ray routercommon/common.proto uses varint and bytes in these records.
// Reject unsupported wire types or truncated fields rather than assuming a miss.
type geoWire []byte

func (p *geoWire) field() (key, num uint64, data []byte) {
	k, n := binary.Uvarint(*p)
	if n <= 0 || k < 8 {
		return
	}
	v, m := binary.Uvarint((*p)[n:])
	if m <= 0 {
		return
	}
	rest := (*p)[n+m:]
	switch k & 7 {
	case 0:
		*p = rest
		return k, v, nil
	case 2:
		if v > uint64(len(rest)) {
			return
		}
		*p = rest[v:]
		return k, 0, rest[:v]
	}
	return
}

// Consume one length-delimited CIDR/domain at a time. The same 16 KiB
// buffer is reused across all country lists in the trace.
func geoContains(ctx context.Context, reader *bufio.Reader, site bool, value string) (bool, bool) {
	ip, _ := netip.ParseAddr(value)
	var matched, inverse, unknown bool
	var consumed int
	for {
		// Peek returns a borrowed slice. Advance only after the caller has
		// finished comparing all values in the previous row.
		if consumed > 0 {
			_, _ = reader.Discard(consumed)
			consumed = 0
		}
		if ctx.Err() != nil {
			return false, false
		}
		key, err := binary.ReadUvarint(reader)
		if err == io.EOF {
			break
		}
		if err != nil || key < 8 {
			return false, false
		}
		v, err := binary.ReadUvarint(reader)
		if err != nil {
			return false, false
		}
		if key&7 == 0 {
			if key == 24 && !site {
				inverse = v != 0
			}
			continue
		}
		if key&7 != 2 || v > uint64(reader.Size()) {
			return false, false
		}
		if key != 18 {
			if _, err = reader.Discard(int(v)); err != nil {
				return false, false
			}
			continue
		}
		row, err := reader.Peek(int(v))
		if err != nil {
			return false, false
		}
		var kind uint64
		var val []byte
		item := geoWire(row)
		for len(item) > 0 {
			k, n, b := item.field()
			switch k {
			case 0:
				return false, false
			case 8, 16:
				kind = n
			case 10, 18:
				val = b
			}
		}
		if len(val) == 0 {
			return false, false
		}
		consumed = int(v)
		if !site {
			addr, ok := netip.AddrFromSlice(val)
			if !ok || kind > uint64(addr.BitLen()) {
				return false, false
			}
			matched = matched || netip.PrefixFrom(addr, int(kind)).Contains(ip)
			continue
		}
		switch kind {
		case 0:
			matched = strings.Contains(value, string(val))
		case 1:
			if len(val) > 1024 {
				unknown = true
				continue
			}
			pattern, e := regexp.Compile(string(val))
			if e != nil {
				unknown = true
				continue
			}
			matched = pattern.MatchString(value)
		case 2:
			matched = compiler.DomainSuffix(value, string(val))
		case 3:
			matched = value == string(val)
		default:
			unknown = true
		}
		if matched {
			return true, true
		}
	}
	return matched != inverse, !unknown
}

var geoRefs = regexp.MustCompile(`(geosite|geoip):['"]?([[:alnum:]_!.-]+)`)

// OpenTraceGeo is local and read-only. Cache answers only for this simulation.
func (m *Manager) OpenTraceGeo(ctx context.Context, config string) (compiler.GeoLookup, func()) {
	files := map[string]*traceFile{}
	type key struct{ kind, code, value string }
	results := map[key][2]bool{}
	budget := 24 << 20
	var reader *bufio.Reader
	return func(kind, code, value string) (bool, bool) {
			if (kind != "geoip" && kind != "geosite") || len(code) > 127 || strings.ContainsAny(code, "@/\\") || ctx.Err() != nil {
				return false, false
			}
			q := key{kind, strings.ToLower(code), value}
			if pair, ok := results[q]; ok {
				return pair[0], pair[1]
			}
			f, opened := files[kind]
			if !opened {
				wanted := map[string]bool{q.code: true}
				// Collect literal tags only. Unrecognized expressions stay unknown.
				for _, ref := range geoRefs.FindAllStringSubmatch(config, 4096) {
					if ref[1] == kind {
						wanted[strings.ToLower(ref[2])] = true
					}
				}
				f = openTraceFile(filepath.Join(m.GeoDataDir(), kind+".dat"), wanted)
				files[kind] = f
			}
			if f == nil {
				return false, false
			}
			r, ok := f.codes[q.code]
			if !ok || r.size > 8<<20 || r.size > budget {
				return false, false
			}
			budget -= r.size
			src := io.NewSectionReader(f.file, r.pos, int64(r.size))
			if reader == nil {
				reader = bufio.NewReaderSize(src, 16<<10)
			} else {
				reader.Reset(src)
			}
			yes, known := geoContains(ctx, reader, kind == "geosite", value)
			results[q] = [2]bool{yes, known}
			return yes, known
		}, func() {
			for _, f := range files {
				if f != nil {
					f.file.Close()
				}
			}
		}
}
