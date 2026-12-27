package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"pcloudsync/internal/mount"
)

func TestDriveSearchStates(t *testing.T) {
	ready := func(context.Context, mount.SearchQuery) (mount.SearchResult, error) {
		return mount.SearchResult{State: "ready", Total: 1, Items: []mount.SearchHit{{Remote: "a/b.jpg"}}}, nil
	}
	building := func(context.Context, mount.SearchQuery) (mount.SearchResult, error) {
		return mount.SearchResult{State: "building"}, nil
	}
	official := func(context.Context, mount.SearchQuery) (mount.SearchResult, error) {
		return mount.SearchResult{}, mount.ErrNoSearch
	}
	on := func(state string) *mountStatus {
		return &mountStatus{Name: netDriveName, Letter: "P", State: state}
	}
	for _, c := range []struct {
		st   *mountStatus
		find searchFunc
		want string
	}{
		{nil, nil, "off"},
		{on("starting"), ready, "starting"},
		{on("waiting"), nil, "starting"},
		{on("backoff"), ready, "starting"},
		{on("held"), nil, "unavailable"},
		{on("degraded"), ready, "unavailable"},
		{on("running"), nil, "unavailable"},
		{on("running"), building, "building"},
		{on("running"), official, "none"},
		{on("running"), ready, "ready"},
	} {
		out, err := searchDrive(context.Background(), json.RawMessage(`{"text":"beach"}`), c.st, c.find)
		if err != nil {
			t.Fatal(c.want, err)
		}
		r := out.(searchReply)
		if r.State != c.want || (len(r.Items) == 1) != (c.want == "ready") {
			t.Errorf("%+v: %+v, want %s", c.st, r, c.want)
		}
		if c.want == "ready" && r.Items[0].Path != `P:\a\b.jpg` {
			t.Errorf("path %q", r.Items[0].Path)
		}
	}
	// A failing drive is an error, not "no matches", and does not repeat the text.
	bad := func(context.Context, mount.SearchQuery) (mount.SearchResult, error) {
		return mount.SearchResult{}, errors.New("rc: beach failed")
	}
	if _, err := searchDrive(context.Background(), json.RawMessage(`{"text":"beach"}`), on("running"), bad); err == nil || strings.Contains(err.Error(), "beach") {
		t.Errorf("failing drive: %v", err)
	}
}

func TestDriveSearchChecksInput(t *testing.T) {
	var got mount.SearchQuery
	find := func(_ context.Context, q mount.SearchQuery) (mount.SearchResult, error) {
		got = q
		return mount.SearchResult{State: "ready"}, nil
	}
	st := &mountStatus{State: "running", Letter: "P"}
	for _, raw := range []string{``, `{}`, `{"text":" a "}`, `{"text":"` + strings.Repeat("a", 201) + `"}`, `{"text":"beach","path":"x"}`, `{"text":5}`} {
		if _, err := searchDrive(context.Background(), json.RawMessage(raw), st, find); err == nil {
			t.Errorf("accepted %.40s", raw)
		}
	}
	out, err := searchDrive(context.Background(), json.RawMessage(`{"text":" éa ","kind":"photo","min_size":5,"after":"2026-01-01T00:00:00Z"}`), st, find)
	if err != nil || got.Text != "éa" || got.Kind != "photo" || got.MinSize != 5 || got.After.Year() != 2026 {
		t.Fatalf("query %+v, %v", got, err)
	}
	if b, _ := json.Marshal(out); !strings.Contains(string(b), `"items":[]`) {
		t.Fatalf("no matches must be an empty list: %s", b)
	}
}

// 200 results in very long folders must fit the agent's pipe (256 KB).
func TestDriveSearchReplyFitsPipe(t *testing.T) {
	long := strings.Repeat("写真&フォルダ/", 100) + "x.jpg"
	find := func(context.Context, mount.SearchQuery) (mount.SearchResult, error) {
		r := mount.SearchResult{State: "ready", Total: 200}
		for i := 0; i < 200; i++ {
			r.Items = append(r.Items, mount.SearchHit{Remote: long})
		}
		return r, nil
	}
	out, err := searchDrive(context.Background(), json.RawMessage(`{"text":"beach"}`), &mountStatus{State: "running", Letter: "P"}, find)
	if err != nil {
		t.Fatal(err)
	}
	r := out.(searchReply)
	if b, _ := json.Marshal(r); len(b) > 210<<10 || len(r.Items) == 0 || len(r.Items) == 200 || !r.More {
		t.Fatalf("%d bytes, %d items, more %v", len(b), len(r.Items), r.More)
	}
}
