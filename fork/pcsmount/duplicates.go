//go:build windows

package pcsmount

import (
	"context"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs/rc"
)

// Fork P-22 (ADR-0027): rc pcs/duplicates lists files with identical content from
// the drive's saved index, which this process holds locked, and starts or stops the
// checksum scan. The filesystem is the one published for pcs/search.

type duplicater interface {
	Duplicates(ctx context.Context, q pcsindex.DupQuery) (pcsindex.Duplicates, error)
}

func init() {
	rc.Add(rc.Call{
		Path:  "pcs/duplicates",
		Title: "Stratus: identical files from the drive's saved index (fork P-22).",
		Fn: func(ctx context.Context, in rc.Params) (rc.Params, error) {
			var q pcsindex.DupQuery
			if err := rc.Reshape(&q, in); err != nil {
				return nil, err
			}
			currentMu.Lock()
			s, _ := currentSearch.(duplicater)
			currentMu.Unlock()
			res := pcsindex.Duplicates{State: pcsindex.SearchNone, Groups: []pcsindex.DupGroup{}}
			if s != nil {
				var err error
				if res, err = s.Duplicates(ctx, q); err != nil {
					return nil, err
				}
			}
			out := rc.Params{}
			return out, rc.Reshape(&out, res)
		},
	})
}
