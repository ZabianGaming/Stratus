//go:build windows

package pcsmount

import (
	"context"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/rc"
)

// Fork P-20 (ADR-0025): rc pcs/search answers searches from the drive's saved
// index, which this process holds locked.

type searcher interface {
	Search(ctx context.Context, q pcsindex.Query) (pcsindex.Result, error)
}

var currentSearch searcher // guarded by currentMu; nil without a saved index

func publishSearch(f fs.Fs) {
	s, _ := f.(searcher)
	currentMu.Lock()
	currentSearch = s
	currentMu.Unlock()
}

func init() {
	rc.Add(rc.Call{
		Path:  "pcs/search",
		Title: "Stratus: search the drive's saved index (fork P-20).",
		Fn: func(ctx context.Context, in rc.Params) (rc.Params, error) {
			var q pcsindex.Query
			if err := rc.Reshape(&q, in); err != nil {
				return nil, err
			}
			currentMu.Lock()
			s := currentSearch
			currentMu.Unlock()
			res := pcsindex.Result{State: pcsindex.SearchNone, Items: []pcsindex.Hit{}}
			if s != nil {
				var err error
				if res, err = s.Search(ctx, q); err != nil {
					return nil, err
				}
			}
			out := rc.Params{}
			return out, rc.Reshape(&out, res)
		},
	})
}
