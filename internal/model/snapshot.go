package model

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"io"
	"strings"
)

// Compact only large entries. The same compressor can be reused while
// loading a file, then released. No compressed representation goes on disk.
type SnapshotPacker struct {
	writer *zlib.Writer
}

type plainSnapshot Snapshot

func (p *SnapshotPacker) Compact(s Snapshot) Snapshot {
	if s.packed != "" || len(s.ConfigDAE)+len(s.StateJSON) < 32<<10 {
		return s
	}
	raw, err := json.Marshal(plainSnapshot(s))
	if err != nil {
		return s
	}
	var b strings.Builder
	if p.writer == nil {
		p.writer, err = zlib.NewWriterLevel(&b, zlib.BestSpeed)
		if err != nil {
			return s
		}
	} else {
		p.writer.Reset(&b)
	}
	if _, err = p.writer.Write(raw); err != nil {
		return s
	}
	if err = p.writer.Close(); err != nil || b.Len() >= len(raw) {
		return s
	}
	return Snapshot{ID: s.ID, Name: s.Name, CreatedAt: s.CreatedAt, packed: b.String()}
}

// WriteJSON streams an immutable snapshot in the original, uncompressed
// wire format. zlib checksum failures abort the atomic state write.
func (s Snapshot) WriteJSON(w io.Writer) error {
	if s.packed == "" {
		data, err := json.Marshal(plainSnapshot(s))
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	reader, err := zlib.NewReader(strings.NewReader(s.packed))
	if err != nil {
		return err
	}
	_, err = io.Copy(w, reader)
	closeErr := reader.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func (s Snapshot) MarshalJSON() ([]byte, error) {
	if s.packed == "" {
		return json.Marshal(plainSnapshot(s))
	}
	var b bytes.Buffer
	if err := s.WriteJSON(&b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func (s Snapshot) Expand() (Snapshot, error) {
	if s.packed == "" {
		return s, nil
	}
	data, err := s.MarshalJSON()
	if err != nil {
		return Snapshot{}, err
	}
	var out Snapshot
	if err = json.Unmarshal(data, &out); err != nil {
		return Snapshot{}, err
	}
	return out, nil
}
