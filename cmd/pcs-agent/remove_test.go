package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
)

const removeSettings = `{
  "remote": "pcs",
  "lease_root_id": 0,
  "roots": [{"name": "photos", "remote": "pcs:Photos", "local": "D:\\Photos", "letter": "M"}],
  "pairs": [{"name": "mirror", "local": "D:\\Mirror", "remote": "pcs:Work", "mode": "two-way", "letter": "L"}]
}`

func removeHome(t *testing.T) string {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(removeSettings), 0o600)
	return h
}

func TestStopPairRemovesOnlyThatPair(t *testing.T) {
	h := removeHome(t)
	owner := openPauseBook(h)
	owner.set("pair", "mirror", true, time.Now())
	restarted := make(chan bool, 1)
	if _, err := syncRemove(context.Background(), json.RawMessage(`{"kind":"pair","name":"mirror"}`), nil, owner,
		journalRecorder{}, func() {}); err == nil {
		t.Fatal("stop without confirmation accepted")
	}
	if _, err := syncRemove(context.Background(), json.RawMessage(`{"kind":"pair","name":"mirror","confirm":true}`), nil, owner,
		journalRecorder{}, func() { restarted <- true }); err != nil {
		t.Fatal(err)
	}
	cfg := loadSettings()
	if len(cfg.Pairs) != 0 || len(cfg.Roots) != 1 || cfg.LeaseRootID == nil || *cfg.LeaseRootID != 0 {
		t.Fatalf("settings after stop: %+v", cfg)
	}
	if b, _ := os.ReadFile(filepath.Join(h, "settings.json.bak")); string(b) != removeSettings {
		t.Fatal("previous settings not kept")
	}
	if owner.paused("pair", "mirror") {
		t.Fatal("pause of the removed pair kept")
	}
	rs, _ := loadRemovals(h)
	if len(rs) != 1 || rs[0].Kind != "pair" || rs[0].Local != `D:\Mirror` {
		t.Fatalf("removal record: %+v", rs)
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("core not restarted")
	}
	if _, err := syncRemove(context.Background(), json.RawMessage(`{"kind":"pair","name":"mirror","confirm":true}`), nil, owner,
		journalRecorder{}, func() {}); err == nil {
		t.Fatal("removed a pair that no longer exists")
	}
}

func TestStopRootRefusesUnverifiableEngine(t *testing.T) {
	h := removeHome(t)
	rr := &rootRunner{workers: map[string]*ondemand.Worker{}, owner: openPauseBook(h), names: map[string]bool{"photos": true}}
	os.MkdirAll(filepath.Join(h, "engines", "photos"), 0o700)
	_, err := syncRemove(context.Background(), json.RawMessage(`{"kind":"root","name":"photos","confirm":true}`), rr, rr.owner,
		journalRecorder{}, func() {})
	if err == nil || !strings.Contains(err.Error(), "cannot confirm") {
		t.Fatalf("stopped a folder whose pending changes are unknown: %v", err)
	}
	if len(loadSettings().Roots) != 1 {
		t.Fatal("settings changed after a refused stop")
	}
	// Never registered (no engine state): nothing can be lost.
	os.RemoveAll(filepath.Join(h, "engines", "photos"))
	if _, err := syncRemove(context.Background(), json.RawMessage(`{"kind":"root","name":"photos","confirm":true}`), rr, rr.owner,
		journalRecorder{}, func() {}); err != nil {
		t.Fatal(err)
	}
}

func TestFinishRemovalsSetsAsideHistoryAndDetaches(t *testing.T) {
	h := removeHome(t)
	hist := filepath.Join(h, "bisync", "mirror")
	os.MkdirAll(hist, 0o700)
	os.WriteFile(filepath.Join(hist, "x.path1.lst"), []byte("listing"), 0o600)
	state := filepath.Join(h, "engines", "photos")
	os.MkdirAll(state, 0o700)
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	saveRemovals(h, []removal{{Kind: "pair", Name: "mirror", Local: `D:\Mirror`, Time: at},
		{Kind: "root", Name: "photos", Local: `D:\Photos`, StateDir: state, Time: at}})
	var detached []string
	old := detachRoot
	detachRoot = func(_ context.Context, _ string, r removal) error { detached = append(detached, r.Local); return nil }
	defer func() { detachRoot = old }()

	// A pair of the same name was added again: its history is still set aside.
	finishRemovals(context.Background(), settings{Pairs: []pairs.Pair{{Name: "mirror"}}}, journalRecorder{})
	if _, err := os.Stat(hist); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale bisync history left where a new pair would reuse it")
	}
	if _, err := os.Stat(filepath.Join(h, "removed", "mirror-20261213-100000", "x.path1.lst")); err != nil {
		t.Fatalf("history not kept aside: %v", err)
	}
	if len(detached) != 1 || detached[0] != `D:\Photos` {
		t.Fatalf("detached %v", detached)
	}
	if rs, _ := loadRemovals(h); len(rs) != 0 {
		t.Fatalf("finished removals kept: %+v", rs)
	}
}

func TestFailedDetachIsRetriedAndReaddedRootIsLeftAlone(t *testing.T) {
	h := removeHome(t)
	state := filepath.Join(h, "engines", "photos")
	os.MkdirAll(state, 0o700)
	saveRemovals(h, []removal{{Kind: "root", Name: "photos", Local: `D:\Photos`, StateDir: state, Time: time.Now()}})
	calls := 0
	detachRetry = time.Millisecond
	defer func() { detachRetry = 2 * time.Second }()
	old := detachRoot
	detachRoot = func(context.Context, string, removal) error { calls++; return errors.New("locked") }
	defer func() { detachRoot = old }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	finishRemovals(ctx, settings{}, journalRecorder{})
	rs, _ := loadRemovals(h)
	if calls == 0 || len(rs) != 1 || rs[0].Error == "" {
		t.Fatalf("failed detach not kept for retry: calls %d, %+v", calls, rs)
	}
	calls = 0
	finishRemovals(ctx, settings{Roots: []ondemand.Root{{Name: "photos"}}}, journalRecorder{})
	if calls != 0 {
		t.Fatal("detached a folder that was added again")
	}
	if rs, _ := loadRemovals(h); len(rs) != 0 {
		t.Fatal("stale removal kept after the folder was added again")
	}
}
