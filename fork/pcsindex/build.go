package pcsindex

import (
	"context"
	"fmt"
	"path"

	"github.com/rclone/rclone/fs"
)

// Lister is the part of the wrapped remote the index lists through (its encoding
// applies to every name). The wrapped fs.Fs with ListR satisfies it.
type Lister interface {
	ListR(ctx context.Context, dir string, cb fs.ListRCallback) error
	List(ctx context.Context, dir string) (fs.DirEntries, error)
}

func idOf(e fs.DirEntry) string {
	if ider, ok := e.(fs.IDer); ok {
		return ider.ID()
	}
	return ""
}

// itemsOf turns listed entries under dir (whose ID is dirID) into items; entries
// whose folder is not among them or dir are skipped, as are entries without an ID.
func itemsOf(ctx context.Context, dir, dirID string, entries fs.DirEntries) []Item {
	ids := map[string]string{dir: dirID}
	for _, e := range entries {
		if _, ok := e.(fs.Directory); ok {
			ids[e.Remote()] = idOf(e)
		}
	}
	items := make([]Item, 0, len(entries))
	for _, e := range entries {
		id := idOf(e)
		pdir := path.Dir(e.Remote())
		if pdir == "." {
			pdir = ""
		}
		parent, ok := ids[pdir]
		if id == "" || !ok || parent == "" {
			fs.Debugf(nil, "pcsindex: skipping %q (no ID or parent)", e.Remote())
			continue
		}
		_, folder := e.(fs.Directory)
		it := Item{ID: id, Parent: parent, Folder: folder, Name: path.Base(e.Remote()), Modified: e.ModTime(ctx)}
		if !folder {
			it.Size = e.Size()
			if h, ok := e.(contentHasher); ok {
				it.Hash = h.ContentHash()
			}
		}
		items = append(items, it)
	}
	return items
}

// Build lists the whole wrapped remote and replaces the index in one transaction.
// The feed position is taken before the listing, so nothing changed during the
// listing is missed (it is replayed from the feed). On error the old index stays.
func Build(ctx context.Context, api API, src Lister, root string, st *Store) error {
	diffid, err := api.DiffLast(ctx)
	if err != nil {
		return fmt.Errorf("pcsindex: feed position: %w", err)
	}
	var entries fs.DirEntries
	if err := src.ListR(ctx, "", func(e fs.DirEntries) error {
		entries = append(entries, e...)
		return nil
	}); err != nil {
		return fmt.Errorf("pcsindex: listing: %w", err)
	}
	items := itemsOf(ctx, "", root, entries)
	if err := st.ReplaceAll(root, items, diffid); err != nil {
		return err
	}
	fs.Infof(nil, "pcsindex: built, %d items, feed at %d", len(items), diffid)
	return nil
}
