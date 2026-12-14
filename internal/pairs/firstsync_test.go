package pairs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (g *rig) firstSync() Result {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return g.r.FirstSync(ctx)
}

// ADR-0015: a first sync that can only add files starts by itself.
func TestFirstSyncStartsWhenNothingToDecide(t *testing.T) {
	g := newRig(t, TwoWay, "")
	put(t, g.remote, "cloud-only.txt", "c")
	put(t, g.local, "local-only.txt", "l")
	if res := g.run(Run); res.Outcome != NeedsInit || !res.FirstSync {
		t.Fatalf("never-synced run: %+v", res)
	}
	res := g.firstSync()
	if res.Outcome != OK || res.Preview == nil || res.Preview.OnlyLocal != 1 || res.Preview.OnlyRemote != 1 {
		t.Fatalf("first sync: %+v %+v", res, res.Preview)
	}
	if get(g.remote, "local-only.txt") != "l" || get(g.local, "cloud-only.txt") != "c" {
		t.Fatal("first sync did not merge")
	}
	put(t, g.local, "later.txt", "x")
	if res := g.run(Run); res.Outcome != OK || get(g.remote, "later.txt") != "x" {
		t.Fatalf("ordinary run after the automatic first sync: %+v", res)
	}
}

// Anything to decide stops for the owner, changes nothing, and is not retried
// by itself (a preview of a big library takes hours); the owner's Init clears it.
func TestFirstSyncWaitsForReviewWhenFilesDiffer(t *testing.T) {
	g := newRig(t, TwoWay, "")
	put(t, g.remote, "shared.txt", "cloud copy")
	put(t, g.local, "shared.txt", "local copy")
	res := g.firstSync()
	if res.Outcome != NeedsInit || !strings.Contains(res.Detail, "different contents") || res.Preview == nil {
		t.Fatalf("held first sync: %+v", res)
	}
	if get(g.local, "shared.txt") != "local copy" || get(g.remote, "shared.txt") != "cloud copy" || g.lease.acquired != 0 {
		t.Fatal("held first sync changed something")
	}
	if _, err := os.Stat(filepath.Join(g.remote, CheckFile)); err == nil {
		t.Fatal("held first sync wrote the marker")
	}
	if again := g.firstSync(); again.Outcome != NeedsInit || again.Preview != nil || !strings.Contains(again.Detail, "different contents") {
		t.Fatalf("second attempt previewed again: %+v", again)
	}
	if res := g.run(Init); res.Outcome != OK {
		t.Fatalf("owner init: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(g.r.WorkDir, reviewFile)); err == nil {
		t.Fatal("review hold kept after the owner's init")
	}
}

func TestFirstSyncProblem(t *testing.T) {
	for _, c := range []struct {
		m    Mode
		p    *PreviewReport
		hold bool
	}{
		{TwoWay, &PreviewReport{Same: 3, OnlyLocal: 2, OnlyRemote: 5}, false},
		{TwoWay, &PreviewReport{Differ: 1}, true},
		{TwoWay, &PreviewReport{Errors: 1}, true},
		{TwoWay, nil, true},
		{Mirror, &PreviewReport{OnlyLocal: 4}, false},
		{Mirror, &PreviewReport{OnlyRemote: 1}, true},
		{Download, &PreviewReport{OnlyRemote: 9, OnlyLocal: 1}, false},
		{Upload, &PreviewReport{Differ: 1}, true},
	} {
		if got := FirstSyncProblem(c.m, c.p) != ""; got != c.hold {
			t.Errorf("%s %+v: hold %v, want %v", c.m, c.p, got, c.hold)
		}
	}
}
