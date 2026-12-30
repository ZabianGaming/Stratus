//go:build windows

package pcsmount

import (
	"context"
	"testing"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/rc"
)

type sizesFs struct {
	searchFs
	got string
}

func (s *sizesFs) Sizes(_ context.Context, id string) (pcsindex.Sizes, error) {
	s.got = id
	return pcsindex.Sizes{State: pcsindex.SearchReady, Items: []pcsindex.SizeRow{{ID: "d2", Name: "b", Folder: true, Size: 5 << 40}}}, nil
}

// The real index filesystem must keep answering this call.
var _ sizer = (*pcsindex.Fs)(nil)

func TestRCSizes(t *testing.T) {
	t.Cleanup(func() { publishSearch(nil) })
	call := rc.Calls.Get("pcs/sizes")
	if call == nil || call.NoAuth {
		t.Fatal("pcs/sizes must exist and require a login")
	}
	for name, f := range map[string]fs.Fs{"not mounted": nil, "no index": struct{ fs.Fs }{}} {
		publishSearch(f)
		if out, err := call.Fn(context.Background(), rc.Params{}); err != nil || out["state"] != "none" {
			t.Fatalf("%s: %v %v", name, out, err)
		}
	}
	s := &sizesFs{}
	publishSearch(s)
	out, err := call.Fn(context.Background(), rc.Params{"folder": "d1"})
	if err != nil || s.got != "d1" {
		t.Fatalf("asked for %q: %v", s.got, err)
	}
	items, _ := out["items"].([]any)
	if out["state"] != "ready" || len(items) != 1 || items[0].(map[string]any)["size"] != float64(5<<40) {
		t.Fatalf("answer %v", out)
	}
	if _, err := call.Fn(context.Background(), rc.Params{"folder": 5}); err == nil {
		t.Fatal("a bad request was accepted")
	}
}
