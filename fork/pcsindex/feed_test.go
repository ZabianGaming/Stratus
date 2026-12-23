package pcsindex

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func moveEntry(src *fakeLister, from, to string) {
	for i, e := range src.entries {
		if e.remote == from {
			src.entries[i].remote = to
		} else if len(e.remote) > len(from) && e.remote[:len(from)+1] == from+"/" {
			src.entries[i].remote = to + e.remote[len(from):]
		}
	}
}

func refresh(t *testing.T, st *Store, src *fakeLister, ev ...Event) []string {
	t.Helper()
	changed, err := Refresh(context.Background(), src, st, st.Affected(ev))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(changed)
	return changed
}

func TestMoveRefreshesOldAndNewParent(t *testing.T) {
	st, src, _ := built(t)
	moveEntry(src, "a/b/c.jpg", "x/c.jpg")
	changed := refresh(t, st, src, Event{Kind: "modifyfile", ID: "f10", Parent: "d3"})
	if !slices.Equal(changed, []string{"a/b", "x"}) {
		t.Fatalf("changed %v, want old and new parent", changed)
	}
	if _, ok := st.Lookup("x/c.jpg"); !ok {
		t.Fatal("not in its new folder")
	}
	if _, ok := st.Lookup("a/b/c.jpg"); ok {
		t.Fatal("still in its old folder")
	}
}

func TestFolderRenameKeepsChildren(t *testing.T) {
	st, src, _ := built(t)
	moveEntry(src, "a/b", "a/z")
	changed := refresh(t, st, src, Event{Kind: "modifyfolder", ID: "d2", Parent: "d1"})
	if !slices.Equal(changed, []string{"a"}) || !slices.Equal(src.lists, []string{"a"}) || len(src.listRs) != 0 {
		t.Fatalf("changed %v, lists %v, listRs %v: want only the parent re-listed", changed, src.lists, src.listRs)
	}
	if it, ok := st.Lookup("a/z/c.jpg"); !ok || it.ID != "f10" {
		t.Fatal("child not under the renamed folder")
	}
}

func TestFolderMovedInIsListed(t *testing.T) {
	st, src, _ := built(t)
	src.entries = append(src.entries,
		fakeEntry{remote: "a/n", id: "d9", folder: true},
		fakeEntry{remote: "a/n/m", id: "d10", folder: true},
		fakeEntry{remote: "a/n/m/p.jpg", id: "f30", size: 7})
	refresh(t, st, src, Event{Kind: "createfolder", ID: "d9", Parent: "d1"})
	if it, ok := st.Lookup("a/n/m/p.jpg"); !ok || it.Size != 7 {
		t.Fatalf("subtree of the folder moved in missing: %+v %v", it, ok)
	}
	if !slices.Equal(src.listRs, []string{"a/n"}) {
		t.Fatalf("listRs %v", src.listRs)
	}
}

func TestEventsOutsideIndexIgnored(t *testing.T) {
	st, src, _ := built(t)
	if d := st.Affected([]Event{{Kind: "createfile", ID: "f99", Parent: "d999"}}); len(d) != 0 {
		t.Fatalf("affected %v", d)
	}
	refresh(t, st, src, Event{Kind: "createfile", ID: "f99", Parent: "d999"})
	if len(src.lists) != 0 {
		t.Fatalf("listed %v", src.lists)
	}
}

// follow runs Follow until cond holds (or 5 s pass) and returns what it notified.
func follow(t *testing.T, st *Store, src *fakeLister, api *fakeAPI, cond func() bool) []string {
	t.Helper()
	backoffMin, backoffMax = time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { backoffMin, backoffMax = 2*time.Second, 5*time.Minute })
	var mu sync.Mutex
	var got []string
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Follow(ctx, api, src, "d0", st, func(p string) { mu.Lock(); got = append(got, p); mu.Unlock() }, 24*time.Hour)
		close(done)
	}()
	for end := time.Now().Add(5 * time.Second); !cond() && time.Now().Before(end); {
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	return got
}

func TestFollowResumesFromSavedDiffID(t *testing.T) {
	st, src, api := built(t)
	api.diffs = []fakeDiff{{next: 8}}
	follow(t, st, src, api, func() bool { return len(api.Froms()) >= 2 })
	if f := api.Froms(); len(f) < 2 || f[0] != 7 || f[1] != 8 {
		t.Fatalf("diff asked from %v, want 7 then 8", f)
	}
	if st.DiffID() != 8 {
		t.Fatalf("diffid %d", st.DiffID())
	}
}

func TestDiffIDNotAdvancedOnRefreshError(t *testing.T) {
	st, src, api := built(t)
	src.err = errors.New("network")
	ev := []Event{{Kind: "createfile", ID: "f40", Parent: "d1"}}
	api.diffs = []fakeDiff{{next: 8, ev: ev}, {next: 8, ev: ev}}
	follow(t, st, src, api, func() bool { return len(api.Froms()) >= 3 })
	if f := api.Froms(); f[1] != 7 || st.DiffID() != 7 {
		t.Fatalf("froms %v diffid %d: the failed batch must be asked for again", f, st.DiffID())
	}
}

func TestFollowRebuildsOnReset(t *testing.T) {
	st, src, api := built(t)
	src.entries = append(src.entries, fakeEntry{remote: "x/new.jpg", id: "f50", size: 1})
	api.diffs = []fakeDiff{{reset: true}}
	api.last = 20
	got := follow(t, st, src, api, func() bool { _, ok := st.Lookup("x/new.jpg"); return ok })
	if _, ok := st.Lookup("x/new.jpg"); !ok || !slices.Contains(got, "") || st.DiffID() != 20 {
		t.Fatalf("reset did not rebuild: notified %v diffid %d", got, st.DiffID())
	}
}

func TestDailyRelistNotifiesOnlyDifferences(t *testing.T) {
	st, src, api := built(t)
	for i, e := range src.entries {
		if e.remote == "x/y.mp4" {
			src.entries[i].size = 6000
		}
	}
	changed, err := relist(context.Background(), api, src, "d0", st)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(changed, []string{"x"}) {
		t.Fatalf("changed %v, want only x", changed)
	}
	if it, _ := st.Lookup("x/y.mp4"); it.Size != 6000 {
		t.Fatal("difference not applied")
	}
	if st.DiffID() != 7 {
		t.Fatalf("diffid %d: a re-list keeps the feed position", st.DiffID())
	}
}

// A folder deleted on pCloud: re-listing it fails with "not found"; that is the
// change, not an error, and its parent drops it (review C1).
func TestDeletedFolderIsDroppedNotRetried(t *testing.T) {
	st, src, _ := built(t)
	var kept []fakeEntry
	for _, e := range src.entries {
		if e.remote != "a/b" && !strings.HasPrefix(e.remote, "a/b/") {
			kept = append(kept, e)
		}
	}
	src.entries = kept
	// Only the files' events name the deleted folder as their parent.
	changed, err := Refresh(context.Background(), src, st, st.Affected([]Event{
		{Kind: "deletefile", ID: "f10", Parent: "d2"}, {Kind: "deletefile", ID: "f11", Parent: "d2"}}))
	if err != nil {
		t.Fatalf("a deleted folder made the batch fail (it would be retried forever): %v", err)
	}
	if _, ok := st.Lookup("a/b"); ok {
		t.Fatal("deleted folder still indexed")
	}
	if !slices.Contains(changed, "a") {
		t.Fatalf("changed %v: the parent must refresh", changed)
	}
}

// Folder events flush the wrapped remote's folder-ID cache before re-listing:
// a path renamed and recreated must not resolve to the old folder (review I1).
func TestFolderEventsFlushWrappedFolderCache(t *testing.T) {
	st, src, api := built(t)
	api.diffs = []fakeDiff{{next: 8, ev: []Event{{Kind: "modifyfolder", ID: "d2", Parent: "d1"}}}, {next: 9, ev: []Event{{Kind: "modifyfile", ID: "f10", Parent: "d2"}}}}
	follow(t, st, src, api, func() bool { return st.DiffID() == 9 })
	if src.flushes != 1 {
		t.Fatalf("flushed %d times, want once (folder event only)", src.flushes)
	}
}

// pCloud errors other than log-in and rate limit never rebuild back to back:
// a whole-account listing at most every rebuildMin (review I3).
func TestRepeatedResetsDoNotRebuildBackToBack(t *testing.T) {
	st, src, api := built(t)
	api.diffs = []fakeDiff{{reset: true}, {reset: true}, {reset: true}, {reset: true}}
	follow(t, st, src, api, func() bool { return len(api.Froms()) >= 5 })
	if n := len(src.listRs); n > 1 {
		t.Fatalf("%d whole-account listings in a row", n)
	}
}
