// Package feed listens to pCloud's change feed (diff) for one remote and wakes
// the syncs whose pCloud folder an event concerns (ADR-0020). Events are hints
// only: whenever the feed cannot be trusted (an error, a refused position, a
// long silence such as sleep) it wakes every sync and reports itself
// unhealthy, so the syncs fall back to their regular interval. It never
// concludes that nothing changed.
package feed

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"pcloudsync/internal/pcloudapi"
)

type API interface {
	DiffLast(ctx context.Context) (int64, error)
	Diff(ctx context.Context, from int64) (int64, []pcloudapi.DiffEntry, error)
	Subfolders(ctx context.Context, folder uint64) (pcloudapi.Folder, error)
}

type Feed struct {
	API    API
	Root   uint64   // the remote's root folder (root_folder_id; 0 = whole account)
	Ignore []uint64 // folders whose changes never wake anything (the lease folder)
	// Wake is called with the syncs to run now. Health reports per sync
	// whether the feed watches it (false: use the regular interval).
	Wake    func(names []string)
	Health  func(name string, ok bool)
	Now     func() time.Time
	Backoff func(n int) time.Duration // wait after the nth consecutive failure
	Gap     time.Duration             // silence longer than this = unsure

	pairs    []*pair
	parent   map[uint64]uint64 // folder -> parent folder
	item     map[string]uint64 // "f<id>"/"d<id>" -> last known parent
	resolved time.Time         // last attempt to resolve missing pair folders
}

type pair struct {
	name, path string
	id         uint64
	ok         bool // folder resolved
}

const (
	maxDepth   = 64
	maxEntries = 500_000 // cache bound; cleared when exceeded
)

// Add registers a sync by its folder path relative to Root ("" = Root). Call
// before Run.
func (f *Feed) Add(name, remotePath string) {
	f.pairs = append(f.pairs, &pair{name: name, path: strings.Trim(strings.ReplaceAll(remotePath, `\`, "/"), "/")})
}

func (f *Feed) now() time.Time {
	if f.Now != nil {
		return f.Now().Round(0)
	}
	return time.Now().Round(0) // wall clock: a sleeping PC must count as silence
}

func (f *Feed) backoff(n int) time.Duration {
	if f.Backoff != nil {
		return f.Backoff(n)
	}
	d := 30 * time.Second
	for i := 0; i < n && d < 5*time.Minute; i++ {
		d *= 2
	}
	return min(d, 5*time.Minute)
}

func (f *Feed) gap() time.Duration {
	if f.Gap > 0 {
		return f.Gap
	}
	return 10 * time.Minute
}

// Run listens until ctx ends.
func (f *Feed) Run(ctx context.Context) {
	f.parent, f.item = map[uint64]uint64{}, map[string]uint64{}
	f.resolvePairs(ctx)
	healthy, fails := false, 0
	var pos int64
	var last time.Time
	for ctx.Err() == nil {
		if !healthy {
			p, err := f.API.DiffLast(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				f.report(false)
				if !sleep(ctx, f.backoff(fails)) {
					return
				}
				fails++
				continue
			}
			// A fresh position: anything before it is covered by the runs woken now.
			pos, healthy, fails, last = p, true, 0, f.now()
			f.report(true)
			f.wakeAll()
			continue
		}
		next, entries, err := f.API.Diff(ctx, pos)
		if ctx.Err() != nil {
			return
		}
		if err != nil && !errors.Is(err, pcloudapi.ErrNoChange) {
			healthy = false
			f.report(false)
			f.wakeAll()
			if !sleep(ctx, f.backoff(fails)) {
				return
			}
			fails++
			continue
		}
		now := f.now()
		if now.Sub(last) > f.gap() {
			f.wakeAll() // the PC slept or the network stalled: events may be missing
		}
		last, pos = now, next
		if names := f.place(ctx, entries); len(names) > 0 {
			f.Wake(names)
		}
		if f.missing() && now.Sub(f.resolved) > 5*time.Minute {
			f.resolvePairs(ctx)
			f.report(true)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (f *Feed) names() []string {
	var out []string
	for _, p := range f.pairs {
		out = append(out, p.name)
	}
	return out
}

func (f *Feed) wakeAll() {
	if n := f.names(); len(n) > 0 {
		f.Wake(n)
	}
}

// report tells each sync whether the feed watches it: only when the feed is
// healthy and the sync's folder is resolved.
func (f *Feed) report(healthy bool) {
	for _, p := range f.pairs {
		f.Health(p.name, healthy && p.ok)
	}
}

func (f *Feed) missing() bool {
	for _, p := range f.pairs {
		if !p.ok {
			return true
		}
	}
	return false
}

// resolvePairs finds each unresolved sync's folder ID by name from Root. A
// folder that does not exist yet (made by the sync's first run) is retried
// later; until then that sync keeps its regular interval.
func (f *Feed) resolvePairs(ctx context.Context) {
	f.resolved = f.now()
	for _, p := range f.pairs {
		if p.ok {
			continue
		}
		id, ok := f.Root, true
		if p.path != "" {
			for _, seg := range strings.Split(p.path, "/") {
				md, err := f.API.Subfolders(ctx, id)
				if err != nil {
					ok = false
					break
				}
				f.learn(md)
				found := false
				for _, pass := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
					for _, c := range md.Contents {
						if c.IsFolder && pass(c.Name, seg) {
							id, found = c.ID, true
							break
						}
					}
					if found {
						break
					}
				}
				if !found {
					ok = false
					break
				}
			}
		}
		if ok {
			p.id, p.ok = id, true
		}
	}
}

// learn records the parents a listing shows.
func (f *Feed) learn(md pcloudapi.Folder) {
	if len(f.parent) > maxEntries {
		f.parent = map[uint64]uint64{}
	}
	if md.ID != 0 || md.Parent != 0 {
		f.parent[md.ID] = md.Parent
	}
	for _, c := range md.Contents {
		if c.IsFolder {
			f.parent[c.ID] = md.ID
		}
	}
}

// place returns the syncs the entries concern, each once.
func (f *Feed) place(ctx context.Context, entries []pcloudapi.DiffEntry) []string {
	hit := map[string]bool{}
	all := false
	for _, e := range entries {
		m := e.Meta
		var key string
		var start uint64
		switch {
		case m.IsFolder || strings.HasSuffix(e.Event, "folder"):
			if m.FolderID == 0 {
				continue
			}
			key, start = "d"+strconv.FormatUint(m.FolderID, 10), m.FolderID
		case m.FileID != 0:
			key, start = "f"+strconv.FormatUint(m.FileID, 10), m.ParentFolderID
		default:
			continue // account-level events (sharing, user info)
		}
		if len(f.item) > maxEntries {
			f.item = map[string]uint64{}
		}
		prev, known := f.item[key]
		if key[0] == 'd' {
			if p, ok := f.parent[m.FolderID]; ok {
				prev, known = p, true
			}
			f.parent[m.FolderID] = m.ParentFolderID
		}
		f.item[key] = m.ParentFolderID
		starts := []uint64{start}
		if known && prev != m.ParentFolderID {
			starts = append(starts, prev) // moved: the sync it left changed too
		}
		for _, s := range starts {
			names, sure := f.locate(ctx, s)
			if !sure {
				all = true
			}
			for _, n := range names {
				hit[n] = true
			}
		}
		if strings.HasPrefix(e.Event, "delete") && key[0] == 'd' {
			delete(f.parent, m.FolderID)
			delete(f.item, key)
		}
	}
	if all {
		return f.names()
	}
	var out []string
	for _, p := range f.pairs {
		if hit[p.name] {
			out = append(out, p.name)
		}
	}
	return out
}

// locate walks up from folder id and returns the syncs whose folder it is in.
// sure is false when the chain cannot be followed (an unknown, deleted folder):
// the caller then wakes every sync.
func (f *Feed) locate(ctx context.Context, id uint64) (names []string, sure bool) {
	for depth := 0; depth < maxDepth; depth++ {
		for _, ig := range f.Ignore {
			if id == ig {
				return nil, true
			}
		}
		for _, p := range f.pairs {
			if p.ok && p.id == id {
				names = append(names, p.name)
			}
		}
		if id == f.Root {
			return names, true
		}
		if id == 0 {
			return nil, true // above this remote's root: not ours
		}
		parent, ok := f.parent[id]
		if !ok {
			md, err := f.API.Subfolders(ctx, id)
			if err != nil {
				return nil, false
			}
			f.learn(md)
			if parent, ok = f.parent[id]; !ok {
				return nil, false
			}
		}
		id = parent
	}
	return nil, false
}
