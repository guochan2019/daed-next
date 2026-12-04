package api

import (
	"maps"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"

	"daed-next/internal/model"
)

func canonicalClientKey(raw string) string {
	kind, address, _ := strings.Cut(raw, ":")
	switch kind {
	case "mac":
		mac, err := net.ParseMAC(address)
		if err == nil && len(mac) == 6 && mac[0]&1 == 0 && mac.String() != "00:00:00:00:00:00" {
			return "mac:" + mac.String()
		}
	case "ip":
		ip, err := netip.ParseAddr(address)
		if err == nil && ip.Zone() == "" && ip.Unmap().IsPrivate() {
			return "ip:" + ip.Unmap().String()
		}
	}
	return ""
}

func (s *Server) handleClientMeta(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key        string
		Alias      *string
		Hidden     *bool
		RestoreAll bool
	}
	if err := decodeJSONBody(w, r, smallBodyLimit, &req); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	key := canonicalClientKey(req.Key)
	if req.RestoreAll && (req.Key != "" || req.Alias != nil || req.Hidden != nil) ||
		!req.RestoreAll && (key == "" || (req.Alias == nil && req.Hidden == nil)) {
		writeJSON(w, 400, map[string]string{"error": "终端标识或更新字段无效"})
		return
	}
	if req.Alias != nil {
		alias := strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, *req.Alias))
		if utf8.RuneCountInString(alias) > 64 {
			writeJSON(w, 400, map[string]string{"error": "备注名最多 64 个字符"})
			return
		}
		req.Alias = &alias
	}
	s.mu.Lock()
	prev := s.state.ClientMeta
	next := maps.Clone(prev)
	if next == nil {
		next = make(map[string]model.ClientMeta)
	}
	if req.RestoreAll {
		for k, v := range next {
			if v.Alias == "" {
				delete(next, k)
			} else if v.Hidden {
				v.Hidden = false
				next[k] = v
			}
		}
	} else {
		v := next[key]
		if req.Alias != nil {
			v.Alias = *req.Alias
		}
		if req.Hidden != nil {
			v.Hidden = *req.Hidden
		}
		if v == (model.ClientMeta{}) {
			delete(next, key)
		} else {
			next[key] = v
		}
	}
	if !maps.Equal(prev, next) {
		s.state.ClientMeta = next
		if err := s.persistStateUnlocked(); err != nil {
			s.state.ClientMeta = prev
			s.mu.Unlock()
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
	}
	revision := s.state.Revision
	s.mu.Unlock()
	writeJSON(w, 200, map[string]any{"ok": true, "revision": revision, "clientMeta": next})
}
