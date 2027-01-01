package api

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"

	"daed-next/internal/daemon"
	"daed-next/internal/model"
)

// Copy only retained entries so the oldest payload can be collected.
func prependSnapshot(snap model.Snapshot, previous []model.Snapshot) []model.Snapshot {
	next := make([]model.Snapshot, 1+min(19, len(previous)))
	next[0] = new(model.SnapshotPacker).Compact(snap)
	copy(next[1:], previous)
	return next
}

func snapshotList(snapshots []model.Snapshot) []model.Snapshot {
	if snapshots == nil {
		return nil
	}
	list := make([]model.Snapshot, len(snapshots))
	for i, s := range snapshots {
		list[i] = model.Snapshot{ID: s.ID, Name: s.Name, CreatedAt: s.CreatedAt}
	}
	return list
}

// Decode the live configuration field by field and snapshots one at a time.
// Decoder.Decode(&state) would buffer the entire backup history before
// returning the first snapshot. Derive keys from the model's JSON tags.
func readPanelState(r io.Reader, st *model.AppState) error {
	dec := json.NewDecoder(r)
	expect := func(d json.Delim) error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if t != d {
			return errors.New("状态文件结构错误")
		}
		return nil
	}
	if err := expect('{'); err != nil {
		return err
	}
	v := reflect.ValueOf(st).Elem()
	fields := make(map[string]any, v.NumField())
	for i := 0; i < v.NumField(); i++ {
		key, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if key != "" && key != "-" && v.Field(i).CanInterface() {
			fields[strings.ToLower(key)] = v.Field(i).Addr().Interface()
		}
	}
	var pack model.SnapshotPacker
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := key.(string)
		if !ok {
			return errors.New("状态字段无效")
		}
		name = strings.ToLower(name)
		if name == "snapshots" {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			st.Snapshots = nil
			if token == nil {
				continue
			}
			if token != json.Delim('[') {
				return errors.New("快照列表格式错误")
			}
			st.Snapshots = []model.Snapshot{}
			for dec.More() {
				var snap model.Snapshot
				if err := dec.Decode(&snap); err != nil {
					return err
				}
				st.Snapshots = append(st.Snapshots, pack.Compact(snap))
			}
			if err := expect(']'); err != nil {
				return err
			}
			continue
		}
		dst, known := fields[name]
		if !known {
			dst = new(json.RawMessage)
		}
		if err := dec.Decode(dst); err != nil {
			return err
		}
	}
	if err := expect('}'); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("状态文件尾部存在无效数据")
	}
	return nil
}

// Keep state.json self-contained for older versions and offline recovery.
// Shadow the snapshot field to avoid building a second full state in RAM.
func writePanelState(path string, st model.AppState) error {
	return daemon.WritePrivateStream(path, func(w io.Writer) error {
		head, err := json.Marshal(struct {
			model.AppState
			Snapshots []model.Snapshot `json:"snapshots,omitempty"`
		}{AppState: st})
		if err != nil {
			return err
		}
		b := bufio.NewWriterSize(w, 16<<10)
		if _, err = b.Write(head[:len(head)-1]); err != nil {
			return err
		}
		if st.Snapshots == nil {
			_, err = b.WriteString(`,"snapshots":null}`)
		} else {
			if _, err = b.WriteString(`,"snapshots":[`); err != nil {
				return err
			}
			for i, snap := range st.Snapshots {
				if i > 0 {
					if err = b.WriteByte(','); err != nil {
						return err
					}
				}
				if err = snap.WriteJSON(b); err != nil {
					return err
				}
			}
			_, err = b.WriteString("]}")
		}
		if err != nil {
			return err
		}
		return b.Flush()
	})
}
