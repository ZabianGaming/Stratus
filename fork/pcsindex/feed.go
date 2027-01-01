package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rclone/rclone/fs"
	bolt "go.etcd.io/bbolt"
)

// Errors back off from backoffMin, doubling to backoffMax, and never clear the index.
// A pCloud rate limit pauses for rateLimitPause; a refused log-in stops the feed.
// A feed reset rebuilds at most every rebuildMin (a whole-account listing).
var backoffMin, backoffMax, rateLimitPause, rebuildMin = 2 * time.Second, 5 * time.Minute, time.Hour, 30 * time.Minute

var errRebuildSoon = errors.New("pcsindex: the feed asks for a rebuild again; waiting before listing everything")

// folderEvents reports whether a batch changes folders (renamed, moved, deleted).
func folderEvents(ev []Event) bool {
	for _, e := range ev {
		if strings.Contains(e.Kind, "folder") {
			return true
		}
	}
	return false
}

// Affected names the folders (IDs) to re-list for a batch of feed events: each
// event's parent and, for an item already indexed, its current (old) parent.
// Folders outside the index are dropped.
func (st *Store) Affected(ev []Event) []string {
	root := st.Root()
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	_ = st.db.View(func(tx *bolt.Tx) error {
		isFolder := func(id string) bool {
			if id == root {
				return true
			}
			it, ok := get(tx, id)
			return ok && it.Folder
		}
		for _, e := range ev {
			if isFolder(e.Parent) {
				add(e.Parent)
			}
			if it, ok := get(tx, e.ID); ok {
				add(it.Parent)
			}
		}
		return nil
	})
	return out
}

// Refresh re-lists the given folders through the wrapped remote and applies them.
// A child folder new to the index is listed recursively. It returns the paths of
// the folders that changed, before and after (a moved folder has both). On error
// nothing after the failed listing is applied; the caller retries the batch.
func Refresh(ctx context.Context, src Lister, st *Store, dirs []string) ([]string, error) {
	type listing struct {
		id, path string
		items    []Item
	}
	var ls []listing
	changed := map[string]bool{}
	queued := map[string]bool{}
	for _, id := range dirs {
		queued[id] = true
	}
	for i := 0; i < len(dirs); i++ {
		id := dirs[i]
		p, ok := st.PathOf(id)
		if !ok {
			continue
		}
		entries, err := src.List(ctx, p)
		if errors.Is(err, fs.ErrorDirNotFound) && p != "" {
			// Deleted (or moved away) on pCloud: that is the change. Its parent's
			// listing drops it (review C1).
			changed[p] = true
			if it, ok := st.Lookup(p); ok && !queued[it.Parent] {
				queued[it.Parent] = true
				dirs = append(dirs, it.Parent)
			}
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("pcsindex: re-list %q: %w", p, err)
		}
		ls = append(ls, listing{id, p, itemsOf(ctx, p, id, entries)})
		changed[p] = true
	}
	// Items that moved between listed folders go first, so a folder that left one
	// parent for another keeps its subtree.
	var fresh []Item
	for _, l := range ls {
		for _, it := range l.items {
			if p, ok := st.PathOf(it.ID); !ok {
				if it.Folder {
					fresh = append(fresh, it)
				}
			} else if old, _ := st.Lookup(p); old.Parent != it.Parent {
				if err := st.Put(it); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, l := range ls {
		gone, err := st.ReplaceChildren(l.id, l.items)
		if err != nil {
			return nil, err
		}
		for _, g := range gone {
			changed[g] = true
		}
	}
	for _, f := range fresh {
		p, ok := st.PathOf(f.ID)
		if !ok {
			continue
		}
		var entries fs.DirEntries
		if err := src.ListR(ctx, p, func(e fs.DirEntries) error { entries = append(entries, e...); return nil }); err != nil {
			return nil, fmt.Errorf("pcsindex: list new folder %q: %w", p, err)
		}
		for _, it := range itemsOf(ctx, p, f.ID, entries) {
			if err := st.Put(it); err != nil {
				return nil, err
			}
		}
	}
	for _, l := range ls {
		if p, ok := st.PathOf(l.id); ok {
			changed[p] = true
		}
	}
	out := make([]string, 0, len(changed))
	for p := range changed {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// all returns every indexed item.
func (st *Store) all() (out []Item) {
	_ = st.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bItems).ForEach(func(k, v []byte) error {
			if it, ok := get(tx, string(k)); ok {
				out = append(out, it)
			}
			return nil
		})
	})
	return out
}

// ListedAt is when the index was last listed in full.
func (st *Store) ListedAt() time.Time {
	n, _ := strconv.ParseInt(st.meta("listed"), 10, 64)
	return time.Unix(n, 0)
}

func signatures(items []Item) map[string][]string {
	m := map[string][]string{}
	for _, it := range items {
		m[it.Parent] = append(m[it.Parent], fmt.Sprintf("%s|%s|%v|%d|%d", it.ID, it.Name, it.Folder, it.Size, it.Modified.UnixNano()))
	}
	for _, s := range m {
		sort.Strings(s)
	}
	return m
}

// relist lists the whole remote again (events are hints only), replaces the index
// and returns the paths of the folders whose contents differed. The feed position
// is kept: replaying the feed from it only re-lists folders.
func relist(ctx context.Context, api API, src Lister, root string, st *Store) ([]string, error) {
	var entries fs.DirEntries
	if err := src.ListR(ctx, "", func(e fs.DirEntries) error { entries = append(entries, e...); return nil }); err != nil {
		return nil, fmt.Errorf("pcsindex: daily listing: %w", err)
	}
	items := itemsOf(ctx, "", root, entries)
	before, after := signatures(st.all()), signatures(items)
	var changed []string
	for parent := range union(before, after) {
		if fmt.Sprint(before[parent]) != fmt.Sprint(after[parent]) {
			if p, ok := st.PathOf(parent); ok {
				changed = append(changed, p)
			}
		}
	}
	if err := st.ReplaceAll(root, items, st.DiffID()); err != nil {
		return nil, err
	}
	sort.Strings(changed)
	return changed, nil
}

func union(a, b map[string][]string) map[string]bool {
	u := map[string]bool{}
	for k := range a {
		u[k] = true
	}
	for k := range b {
		u[k] = true
	}
	return u
}

// Follow keeps the index current until ctx ends: it builds the index if needed,
// long-polls the feed from the saved position, re-lists the folders each batch
// names and only then advances the position, rebuilds on a feed reset
// (notifying "" = everything), and re-lists in full every daily, or at once when
// the last full listing was by a version that kept no content hashes.
func Follow(ctx context.Context, api API, src Lister, root string, st *Store, notify func(path string), daily time.Duration) {
	wait := backoffMin
	var lastBuild time.Time
	rebuild := func() error {
		if !lastBuild.IsZero() && time.Since(lastBuild) < rebuildMin {
			return errRebuildSoon
		}
		lastBuild = time.Now()
		return Build(ctx, api, src, root, st)
	}
	fail := func(err error) bool {
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(err, ErrAuth) {
			fs.Logf(nil, "%v; the index stops following changes until the drive restarts", err)
			return false
		}
		pause := wait
		if errors.Is(err, ErrRateLimited) {
			pause = rateLimitPause
		}
		fs.Logf(nil, "%v; retrying in %v", err, pause)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pause):
		}
		wait = min(wait*2, backoffMax)
		return true
	}
	for ctx.Err() == nil {
		if !st.Ready() {
			if err := Build(ctx, api, src, root, st); err != nil {
				if !fail(err) {
					return
				}
				continue
			}
			notify("")
		}
		if daily > 0 && (time.Since(st.ListedAt()) >= daily || !st.Hashed()) {
			changed, err := relist(ctx, api, src, root, st)
			if err != nil {
				if !fail(err) {
					return
				}
				continue
			}
			for _, p := range changed {
				notify(p)
			}
		}
		next, ev, reset, err := api.Diff(ctx, st.DiffID())
		if err != nil {
			if !fail(err) {
				return
			}
			continue
		}
		if reset {
			if err := rebuild(); err != nil {
				if !fail(err) {
					return
				}
				continue
			}
			notify("")
			wait = backoffMin
			continue
		}
		if folderEvents(ev) {
			// The wrapped remote maps paths to folder IDs; a renamed, moved or
			// deleted folder leaves that map stale (review I1).
			if fl, ok := src.(interface{ DirCacheFlush() }); ok {
				fl.DirCacheFlush()
			}
		}
		changed, err := Refresh(ctx, src, st, st.Affected(ev))
		if err != nil {
			if !fail(err) {
				return
			}
			continue
		}
		if err := st.SetDiffID(next); err != nil {
			if !fail(err) {
				return
			}
			continue
		}
		for _, p := range changed {
			notify(p)
		}
		wait = backoffMin
	}
}
