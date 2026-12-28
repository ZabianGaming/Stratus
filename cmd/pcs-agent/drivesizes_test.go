package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"pcloudsync/internal/mount"
)

func TestDriveSizesStates(t *testing.T) {
	answer := func(s mount.Sizes, err error) sizesFunc {
		return func(context.Context, string) (mount.Sizes, error) { return s, err }
	}
	ready := answer(mount.Sizes{State: "ready", Remote: "a:b", Total: mount.SizeRow{ID: "d1", Name: "a:b", Folder: true, Size: 7},
		Items: []mount.SizeRow{{ID: "f1", Name: "c?.jpg", Size: 7}}}, nil)
	on := func(state string) *mountStatus {
		return &mountStatus{Name: netDriveName, Letter: "P", State: state}
	}
	for _, c := range []struct {
		st   *mountStatus
		ask  sizesFunc
		want string
	}{
		{nil, nil, "off"},
		{on("starting"), ready, "starting"},
		{on("held"), nil, "unavailable"},
		{on("running"), nil, "unavailable"},
		{on("running"), answer(mount.Sizes{State: "building"}, nil), "building"},
		{on("running"), answer(mount.Sizes{}, mount.ErrNoSearch), "none"},
		{on("running"), ready, "ready"},
	} {
		out, err := driveSizes(context.Background(), json.RawMessage(`{"folder":"d1"}`), c.st, c.ask)
		if err != nil {
			t.Fatal(c.want, err)
		}
		r := out.(sizesReply)
		if r.State != c.want || r.Items == nil || (r.Total.Size == 7) != (c.want == "ready") {
			t.Errorf("%+v: %+v, want %s", c.st, r, c.want)
		}
		if c.want == "ready" && (r.Total.Path != "P:\\a\uf03ab" || r.Items[0].Path != "P:\\a\uf03ab\\c\uf03f.jpg") {
			t.Errorf("paths %+q, %+q", r.Total.Path, r.Items[0].Path)
		}
	}
	// A failing drive is an error, not zeros, and does not repeat names.
	if _, err := driveSizes(context.Background(), json.RawMessage(`{}`), on("running"), answer(mount.Sizes{}, errors.New("rc: Secret failed"))); err == nil || strings.Contains(err.Error(), "Secret") {
		t.Errorf("failing drive: %v", err)
	}
}

func TestDriveSizesChecksInput(t *testing.T) {
	got := "unset"
	ask := func(_ context.Context, id string) (mount.Sizes, error) {
		got = id
		return mount.Sizes{State: "ready", Items: []mount.SizeRow{{ID: "f1", Name: "x"}}}, nil
	}
	st := &mountStatus{State: "running", Letter: "p"}
	for _, raw := range []string{``, `{"folder":"f1"}`, `{"folder":"d1/x"}`, `{"folder":"d"}`, `{"folder":"d1\n"}`, `{"folder":5}`, `{"path":"x"}`} {
		if _, err := driveSizes(context.Background(), json.RawMessage(raw), st, ask); err == nil || got != "unset" {
			t.Errorf("accepted %q (asked for %q)", raw, got)
		}
	}
	out, err := driveSizes(context.Background(), json.RawMessage(`{}`), st, ask)
	if err != nil || got != "" || out.(sizesReply).Total.Path != `P:\` || out.(sizesReply).Items[0].Path != `P:\x` {
		t.Fatalf("top: asked %q, %+v, %v", got, out, err)
	}
}

// Long paths must fit the agent's pipe (256 KB), and the rows must still add up.
func TestDriveSizesReplyFitsPipe(t *testing.T) {
	ask := func(context.Context, string) (mount.Sizes, error) {
		s := mount.Sizes{State: "ready", Remote: strings.Repeat("写真&フォルダ/", 100) + "x", RestItems: 5, RestSize: 5, Total: mount.SizeRow{Size: 20105}}
		for i := range 200 {
			s.Items = append(s.Items, mount.SizeRow{ID: fmt.Sprint("f", i), Name: fmt.Sprint(i), Size: int64(200 - i)})
		}
		return s, nil
	}
	out, err := driveSizes(context.Background(), json.RawMessage(`{}`), &mountStatus{State: "running", Letter: "P"}, ask)
	if err != nil {
		t.Fatal(err)
	}
	r := out.(sizesReply)
	sum := r.RestSize
	for _, it := range r.Items {
		sum += it.Size
	}
	if b, _ := json.Marshal(r); len(b) > 210<<10 || len(r.Items) == 0 || len(r.Items)+r.RestItems != 205 || sum != r.Total.Size {
		t.Fatalf("%d bytes, %d items, rest %d, sum %d", len(b), len(r.Items), r.RestItems, sum)
	}
}
