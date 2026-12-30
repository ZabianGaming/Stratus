//go:build windows

package pcsmount

import (
	"context"

	"github.com/rclone/rclone/backend/pcsindex"
	"github.com/rclone/rclone/fs/rc"
)

// Fork P-21 (ADR-0026): rc pcs/sizes answers folder sizes from the drive's saved
// index, which this process holds locked. The filesystem is the one published for
// pcs/search.

type sizer interface {
	Sizes(ctx context.Context, id string) (pcsindex.Sizes, error)
}

func init() {
	rc.Add(rc.Call{
		Path:  "pcs/sizes",
		Title: "Stratus: folder sizes from the drive's saved index (fork P-21).",
		Fn: func(ctx context.Context, in rc.Params) (rc.Params, error) {
			var q struct {
				Folder string `json:"folder"` // pCloud ID, "" for the top
			}
			if err := rc.Reshape(&q, in); err != nil {
				return nil, err
			}
			currentMu.Lock()
			s, _ := currentSearch.(sizer)
			currentMu.Unlock()
			res := pcsindex.Sizes{State: pcsindex.SearchNone, Items: []pcsindex.SizeRow{}}
			if s != nil {
				var err error
				if res, err = s.Sizes(ctx, q.Folder); err != nil {
					return nil, err
				}
			}
			out := rc.Params{}
			return out, rc.Reshape(&out, res)
		},
	})
}
