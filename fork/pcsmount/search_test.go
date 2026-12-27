//go:build windows

package pcsmount

import (
	"context"
	"testing"
	"time"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/rc"
)

type searchFs struct {
	fs.Fs
	got pcsindex.Query
}

func (s *searchFs) Search(_ context.Context, q pcsindex.Query) (pcsindex.Result, error) {
	s.got = q
	return pcsindex.Result{State: pcsindex.SearchReady, Total: 1, Items: []pcsindex.Hit{{Remote: "a/b.jpg", Size: 7}}}, nil
}

func TestRCSearch(t *testing.T) {
	t.Cleanup(func() { publishSearch(nil) })
	call := rc.Calls.Get("pcs/search")
	if call == nil || call.NoAuth {
		t.Fatal("pcs/search must exist and require a login")
	}
	// A drive without the index (or not mounted yet) says so.
	publishSearch(struct{ fs.Fs }{})
	out, err := call.Fn(context.Background(), rc.Params{"text": "b"})
	if err != nil || out["state"] != "none" {
		t.Fatalf("no index: %v %v", out, err)
	}
	s := &searchFs{}
	publishSearch(s)
	out, err = call.Fn(context.Background(), rc.Params{"text": "b", "kind": "photo", "min_size": 5, "after": "2026-01-02T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if s.got.Text != "b" || s.got.Kind != "photo" || s.got.MinSize != 5 || !s.got.After.Equal(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)) || !s.got.Before.IsZero() {
		t.Fatalf("query %+v", s.got)
	}
	items, _ := out["items"].([]any)
	if out["state"] != "ready" || len(items) != 1 || items[0].(map[string]any)["remote"] != "a/b.jpg" {
		t.Fatalf("answer %v", out)
	}
	if _, err := call.Fn(context.Background(), rc.Params{"text": 5}); err == nil {
		t.Fatal("a bad query was accepted")
	}
}
