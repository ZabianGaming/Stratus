package main

import (
	"testing"
	"time"
)

// ADR-0020: a pCloud change wakes the sync, at most once per spacing; while
// the feed watches the sync its next timed check is the full check (6 h),
// otherwise the regular interval.
func TestFeedWakeRunsThePairOncePerSpacing(t *testing.T) {
	m, _, _, _, _ := pairRig(t, 1, func(m *pairManager) {
		m.feedKicks = map[string]chan struct{}{"docs": make(chan struct{}, 1)}
		m.watched = map[string]bool{}
		m.fullEvery, m.feedSpacing = 6*time.Hour, 1500*time.Millisecond
	})
	m.feedHealth("docs", true)
	first := waitRun(t, m, time.Time{})
	if s := pairStateOf(m); s.Watch != "feed" || time.Until(s.NextRun) < 5*time.Hour {
		t.Fatalf("watched sync: watch=%q next run in %v, want ~6h", s.Watch, time.Until(s.NextRun))
	}
	m.feedWake([]string{"docs"})
	m.feedWake([]string{"docs"}) // coalesced
	second := waitRun(t, m, first)
	if gap := second.Sub(first); gap < 1400*time.Millisecond {
		t.Fatalf("feed run %v after the last one, want >= the 1.5 s spacing", gap)
	}
	// The feed stops watching (error, sleep): the next run returns to the interval.
	m.feedHealth("docs", false)
	m.feedWake([]string{"docs"}) // the feed wakes everything when it loses track
	waitRun(t, m, second)
	if s := pairStateOf(m); s.Watch != "interval" || time.Until(s.NextRun) > 6*time.Minute {
		t.Fatalf("unwatched sync: watch=%q next run in %v, want the 5 min interval", s.Watch, time.Until(s.NextRun))
	}
	if second.Sub(first) > 10*time.Second {
		t.Fatal("slow")
	}
}

// waitRun waits for a finished run after `after` and returns its time.
func waitRun(t *testing.T, m *pairManager, after time.Time) time.Time {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if s := pairStateOf(m); s.State == "idle" && s.LastRun.After(after) {
			return s.LastRun
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no run after %v: %+v", after, pairStateOf(m))
	return time.Time{}
}
