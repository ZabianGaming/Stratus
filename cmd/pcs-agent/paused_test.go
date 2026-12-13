package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/pairs"
)

func TestPauseSurvivesRestart(t *testing.T) {
	home := t.TempDir()
	b := openPauseBook(home)
	if changed, err := b.set("pair", "mirror", true, time.Now()); err != nil || !changed {
		t.Fatalf("pause: %v %v", changed, err)
	}
	if changed, _ := b.set("pair", "mirror", true, time.Now()); changed {
		t.Fatal("pausing twice reported a change")
	}
	b2 := openPauseBook(home)
	if !b2.paused("pair", "mirror") || b2.paused("root", "mirror") {
		t.Fatal("pause not kept across restart, or leaked to another kind")
	}
	b2.set("pair", "mirror", false, time.Now())
	if openPauseBook(home).paused("pair", "mirror") {
		t.Fatal("resume not kept")
	}
}

func TestUnreadablePauseFileMeansNothingPaused(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "paused.json"), []byte("{oops"), 0o600)
	b := openPauseBook(home)
	if b.err == nil || b.paused("pair", "mirror") {
		t.Fatal("corrupt pause file not reported, or treated as paused")
	}
}

func newTestPairs(t *testing.T, names ...string) *pairManager {
	m := &pairManager{rec: journalRecorder{}, state: map[string]*pairState{}, kicks: map[string]chan pairs.Op{},
		owner: openPauseBook(t.TempDir())}
	for _, n := range names {
		m.state[n] = &pairState{Name: n, State: "idle"}
		m.kicks[n] = make(chan pairs.Op, 4)
	}
	return m
}

func TestPausedPairRefusesRunsAndResumeQueuesOne(t *testing.T) {
	m := newTestPairs(t, "mirror")
	if _, err := syncPause(json.RawMessage(`{"kind":"pair","name":"mirror","paused":true}`), nil, m); err != nil {
		t.Fatal(err)
	}
	if st := m.status(); !st[0].Paused || st[0].PausedSince.IsZero() {
		t.Fatalf("status does not show the pause: %+v", st[0])
	}
	if _, err := m.command(json.RawMessage(`{"name":"mirror","op":"run"}`)); err == nil || !strings.Contains(err.Error(), "paused") {
		t.Fatalf("Sync now ran while paused: %v", err)
	}
	if _, err := m.command(json.RawMessage(`{"name":"mirror","op":"preview"}`)); err != nil {
		t.Fatalf("read-only preview refused while paused: %v", err)
	}
	<-m.kicks["mirror"] // drain the preview
	if _, err := syncPause(json.RawMessage(`{"kind":"pair","name":"mirror","paused":false}`), nil, m); err != nil {
		t.Fatal(err)
	}
	select {
	case op := <-m.kicks["mirror"]:
		if op != pairs.Run {
			t.Fatalf("resume queued %q", op)
		}
	default:
		t.Fatal("resume did not queue a run")
	}
}

func TestPauseRejectsUnknownSyncs(t *testing.T) {
	m := newTestPairs(t, "mirror")
	rr := &rootRunner{names: map[string]bool{"docs": true}, owner: m.owner}
	for _, p := range []string{`{"kind":"pair","name":"nope","paused":true}`, `{"kind":"root","name":"mirror","paused":true}`,
		`{"kind":"mount","name":"x","paused":true}`} {
		if _, err := syncPause(json.RawMessage(p), rr, m); err == nil {
			t.Errorf("%s accepted", p)
		}
	}
	if _, err := syncPause(json.RawMessage(`{"kind":"root","name":"docs","paused":true}`), rr, m); err != nil || !m.owner.paused("root", "docs") {
		t.Fatalf("root pause: %v", err)
	}
}
