package ruleset

import (
	"bufio"
	"encoding/binary"
	"io"
	"strings"
)

func bytesField(buf []byte, field byte, value []byte) []byte {
	buf = append(buf, field<<3|2)
	buf = binary.AppendUvarint(buf, uint64(len(value)))
	return append(buf, value...)
}

// WriteBodies stores only repeated field 2. These fragments can be reused after
// a tag rename and copied into a GeoSiteList / GeoIPList without decoding.
func WriteBodies(result Result, site, ip io.Writer) error {
	sw, iw := bufio.NewWriter(site), bufio.NewWriter(ip)
	var message, field []byte
	for _, d := range result.Domains {
		message = append(message[:0], 8, byte(d.Type))
		message = bytesField(message, 2, []byte(d.Value))
		field = bytesField(field[:0], 2, message)
		if _, err := sw.Write(field); err != nil {
			return err
		}
	}
	for _, p := range result.CIDRs {
		p = p.Masked()
		message = bytesField(message[:0], 1, p.Addr().AsSlice())
		message = binary.AppendUvarint(append(message, 16), uint64(p.Bits()))
		field = bytesField(field[:0], 2, message)
		if _, err := iw.Write(field); err != nil {
			return err
		}
	}
	if err := sw.Flush(); err != nil {
		return err
	}
	return iw.Flush()
}

func WriteEntry(w io.Writer, tag string, body io.Reader, size int64) error {
	code := bytesField(nil, 1, []byte(strings.ToUpper(tag)))
	header := binary.AppendUvarint([]byte{10}, uint64(len(code))+uint64(size))
	if _, err := w.Write(append(header, code...)); err != nil {
		return err
	}
	_, err := io.CopyN(w, body, size)
	return err
}
