package cache

import (
	"testing"
	"time"
)

func file(name string, size int64, age time.Duration) File {
	return File{Root: "r", Rel: name, Size: size, LastAccess: time.Now().Add(-age)}
}

func names(fs []File) (out []string) {
	for _, f := range fs {
		out = append(out, f.Rel)
	}
	return out
}

func TestPlanFreesOldestFirstDownTo90Percent(t *testing.T) {
	files := []File{file("new", 300, 24*time.Hour), file("old", 300, 72*time.Hour), file("mid", 300, 48*time.Hour)}
	free, need := Plan(files, 960, 1000)
	if !need || len(free) != 1 || free[0].Rel != "old" {
		t.Fatalf("need %v, free %v; want the oldest only (960-300 = 660 <= 900)", need, names(free))
	}
	free, _ = Plan(files, 1000+600, 1000) // 1600: free old (1300), mid (1000), new (700 <= 900)
	if got := names(free); len(got) != 3 || got[0] != "old" || got[1] != "mid" || got[2] != "new" {
		t.Fatalf("order %v", got)
	}
}

func TestPlanNothingAtOrBelow95Percent(t *testing.T) {
	if free, need := Plan([]File{file("a", 500, time.Hour)}, 950, 1000); need || len(free) != 0 {
		t.Fatalf("950 of 1000: need %v free %v", need, names(free))
	}
}

func TestPlanTiesFreeLargerFirst(t *testing.T) {
	at := time.Now().Add(-time.Hour)
	files := []File{{Rel: "small", Size: 100, LastAccess: at}, {Rel: "big", Size: 400, LastAccess: at}}
	if free, _ := Plan(files, 1000, 1000); len(free) != 1 || free[0].Rel != "big" {
		t.Fatalf("free %v", names(free))
	}
}

func TestPlanStopsWhenNothingCanBeFreed(t *testing.T) {
	free, need := Plan(nil, 2000, 1000)
	if !need || len(free) != 0 {
		t.Fatalf("need %v free %v", need, names(free))
	}
}
