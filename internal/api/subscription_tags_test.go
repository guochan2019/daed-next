package api

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"daed-next/internal/model"
)

func TestLegacySubscriptionTags(t *testing.T) {
	s, _, path, _ := newTestServer(t)
	st := s.state.Clone()
	st.Subscriptions = []model.Subscription{
		{ID: "a", Tag: "sub_main", Name: "主力", Enabled: true},
		{ID: "b", Tag: "sub_main", Name: "备用", Enabled: true},
		{ID: "c", Tag: "my-sub 中文", Name: "测试", Enabled: true},
	}
	st.Nodes = nil
	for _, sub := range st.Subscriptions {
		st.Nodes = append(st.Nodes, model.Node{ID: sub.ID, Tag: sub.ID, SubID: sub.ID, SubTag: sub.Tag, Enabled: true, URI: "trojan://pass@" + sub.ID + ".example.org:443#" + sub.ID})
	}
	for i := range st.Groups {
		st.Groups[i].Filter = model.GroupFilterRule{SubTags: []string{"sub_main", "my-sub 中文", "sub_main"}}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	st.Snapshots = []model.Snapshot{{ID: "legacy", StateJSON: string(raw)}}
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s = NewServer(path, s.daeBin, true, s.mgr, s.webFS)
	h := s.Handler()
	check := func(state model.AppState) {
		t.Helper()
		want := []string{"sub_main", "sub_main_2", "my_sub"}
		if len(state.Subscriptions) != 3 || len(state.Nodes) != 3 || !slices.Equal(state.Groups[0].Filter.SubTags, want) {
			t.Fatalf("migration failed: %v %v", state.Subscriptions, state.Groups[0].Filter.SubTags)
		}
		for i, sub := range state.Subscriptions {
			if sub.Tag != want[i] || state.Nodes[i].SubTag != want[i] {
				t.Fatal(sub, state.Nodes[i])
			}
		}
		if normalizeSubscriptionTags(&state) {
			t.Fatal("migration was not idempotent")
		}
	}
	check(s.state.Clone())
	data, err = os.ReadFile(path)
	var disk model.AppState
	if err != nil || json.Unmarshal(data, &disk) != nil {
		t.Fatal("missing migrated state")
	}
	check(disk)
	parse := func(id, tag, name string, code int) {
		t.Helper()
		resp := doJSON(t, h, "POST", "/api/v1/subscriptions/parse", map[string]string{"id": id, "tag": tag, "name": name, "rawContent": "trojan://pass@edge.example.org:443#node"}, nil)
		if resp.Code != code || (code == 200 && !strings.Contains(resp.Body.String(), `"ok":true`)) || (code == 409 && !strings.Contains(resp.Body.String(), "主力")) {
			t.Fatalf("%d %s", resp.Code, resp.Body)
		}
	}
	parse("a", "sub_main", "主力", 200)
	parse("b", "sub_main_2", "备用", 200)
	parse("", "sub_main", "新增", 409)
	parse("b", "sub_main", "备用", 409)
	parse("b", "bad-tag", "备用", 422)
	parse("b", "new_tag", "备用", 200)
	if !slices.Equal(s.state.Groups[0].Filter.SubTags, []string{"sub_main", "new_tag", "my_sub"}) {
		t.Fatal(s.state.Groups[0].Filter.SubTags)
	}
	resp := doJSON(t, h, "POST", "/api/v1/snapshots/restore", map[string]string{"id": "legacy"}, nil)
	if resp.Code != 200 || !strings.Contains(resp.Body.String(), `"ok":true`) {
		t.Fatal(resp.Body.String())
	}
	check(s.state.Clone())
	parse("b", "sub_main_2", "备用", 200)
}

func TestSubscriptionTagReservation(t *testing.T) {
	st := model.AppState{Subscriptions: []model.Subscription{{Tag: "x"}, {Tag: "x"}, {Tag: "x_2"}, {Tag: "中文"}, {Tag: "sub"}}}
	normalizeSubscriptionTags(&st)
	for i, want := range []string{"x", "x_3", "x_2", "sub_2", "sub"} {
		if st.Subscriptions[i].Tag != want {
			t.Fatal(st.Subscriptions)
		}
	}
}
