//go:build windows

package pcsmount

import (
	"context"
	"testing"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/rc"
)

type dupFs struct {
	searchFs
	got pcsindex.DupQuery
}

func (s *dupFs) Duplicates(_ context.Context, q pcsindex.DupQuery) (pcsindex.Duplicates, error) {
	s.got = q
	return pcsindex.Duplicates{State: pcsindex.SearchReady, Groups: []pcsindex.DupGroup{{Size: 5 << 40, Files: []pcsindex.DupFile{{Remote: "a"}}}}}, nil
}

// The real index filesystem must keep answering this call.
var _ duplicater = (*pcsindex.Fs)(nil)

func TestRCDuplicates(t *testing.T) {
	t.Cleanup(func() { publishSearch(nil) })
	call := rc.Calls.Get("pcs/duplicates")
	if call == nil || call.NoAuth {
		t.Fatal("pcs/duplicates must exist and require a login")
	}
	for name, f := range map[string]fs.Fs{"not mounted": nil, "no index": struct{ fs.Fs }{}} {
		publishSearch(f)
		if out, err := call.Fn(context.Background(), rc.Params{}); err != nil || out["state"] != "none" {
			t.Fatalf("%s: %v %v", name, out, err)
		}
	}
	s := &dupFs{}
	publishSearch(s)
	out, err := call.Fn(context.Background(), rc.Params{"offset": 50, "scan": "start"})
	if err != nil || s.got != (pcsindex.DupQuery{Offset: 50, Scan: "start"}) {
		t.Fatalf("asked for %+v: %v", s.got, err)
	}
	groups, _ := out["groups"].([]any)
	if out["state"] != "ready" || len(groups) != 1 || groups[0].(map[string]any)["size"] != float64(5<<40) {
		t.Fatalf("answer %v", out)
	}
	if _, err := call.Fn(context.Background(), rc.Params{"offset": "x"}); err == nil {
		t.Fatal("a bad request was accepted")
	}
}
