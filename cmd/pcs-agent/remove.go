package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/winfs"
)

// Stop (ADR-0014): removing a sync never deletes data on this PC or in pCloud.
// The sync leaves settings.json at once; what must happen with its engine
// stopped (detaching a Cloud Files folder, setting a pair's history aside) is
// recorded in removed.json and done at the next core start, which the removal
// triggers.

type removal struct {
	Kind     string    `json:"kind"`
	Name     string    `json:"name"`
	Local    string    `json:"local"`
	StateDir string    `json:"state_dir,omitempty"` // roots: engine state to detach
	Time     time.Time `json:"time"`
	Done     bool      `json:"done,omitempty"`
	Error    string    `json:"error,omitempty"`
}

func removalsPath(home string) string { return filepath.Join(home, "removed.json") }

func loadRemovals(home string) ([]removal, error) {
	b, err := os.ReadFile(removalsPath(home))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rs []removal
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("removed.json is unreadable: %w", err)
	}
	for i := range rs {
		if rs[i].StateDir != "" {
			rs[i].StateDir = agentpath.Rebase(rs[i].StateDir)
		}
	}
	return rs, nil
}

func saveRemovals(home string, rs []removal) error {
	b, _ := json.MarshalIndent(rs, "", "  ")
	return winfs.WriteFileAtomic(removalsPath(home), b)
}

// removeFromSettings drops one root or pair from settings.json (keeping
// settings.json.bak) and returns its local folder. Other fields are kept
// exactly as they are.
func removeFromSettings(home, kind, name string) (string, error) {
	path := filepath.Join(home, "settings.json")
	old, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(old, &doc); err != nil {
		return "", fmt.Errorf("settings.json is unreadable: %w", err)
	}
	key := map[string]string{"root": "roots", "pair": "pairs"}[kind]
	var items []map[string]any
	if raw, ok := doc[key]; ok && len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &items); err != nil {
			return "", err
		}
	}
	local, kept := "", items[:0]
	for _, it := range items {
		if n, _ := it["name"].(string); n == name {
			local, _ = it["local"].(string)
			continue
		}
		kept = append(kept, it)
	}
	if local == "" {
		return "", fmt.Errorf("%s %q is not in the settings", kind, name)
	}
	doc[key], _ = json.Marshal(kept)
	b, _ := json.MarshalIndent(doc, "", "  ")
	if err := winfs.WriteFileAtomic(path+".bak", old); err != nil {
		return "", err
	}
	return local, winfs.WriteFileAtomic(path, b)
}

// checkRootRemovable refuses to stop a Cloud Files folder while changes made
// on this PC have not reached pCloud: after detaching they would stay on this
// PC only. A root that never registered (no engine state) has nothing to lose.
func (rr *rootRunner) checkRootRemovable(ctx context.Context, name string) error {
	w, ok := rr.workers[name]
	if !ok {
		if _, err := os.Stat(filepath.Join(home(), "engines", name)); errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return errors.New("this folder is not running, so Stratus cannot confirm that every change reached pCloud; fix the problem shown for it first")
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	st, err := w.Status(cctx)
	if err != nil {
		return errors.New("this folder's sync engine is not answering yet; try again in a minute")
	}
	if n := st.PendingCount + st.WritesWaiting; n > 0 {
		msg := fmt.Sprintf("%d change(s) on this PC have not reached pCloud yet; wait until syncing finishes", n)
		if rr.owner.paused("root", name) {
			msg += " (resume this folder first)"
		}
		return errors.New(msg)
	}
	if st.DeletesBlocked != nil {
		return errors.New("deletions are waiting for your review; approve or undo them first")
	}
	return nil
}

// syncRemove handles the "sync-remove" call: Stop in the Syncs list.
func syncRemove(ctx context.Context, raw json.RawMessage, rr *rootRunner, owner *pauseBook, rec journalRecorder, restart func()) (any, error) {
	var p struct {
		syncRef
		Confirm bool `json:"confirm"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if !p.Confirm {
		return nil, errors.New("stopping a sync must be confirmed")
	}
	if p.Kind != "root" && p.Kind != "pair" {
		return nil, fmt.Errorf("unknown sync kind %q", p.Kind)
	}
	if p.Kind == "root" {
		if err := rr.checkRootRemovable(ctx, p.Name); err != nil {
			return nil, err
		}
	}
	rs, err := loadRemovals(home())
	if err != nil {
		return nil, err
	}
	local, err := removeFromSettings(home(), p.Kind, p.Name)
	if err != nil {
		return nil, err
	}
	r := removal{Kind: p.Kind, Name: p.Name, Local: local, Time: time.Now()}
	if p.Kind == "root" {
		r.StateDir = filepath.Join(home(), "engines", p.Name)
	}
	if err := saveRemovals(home(), append(rs, r)); err != nil {
		rec.Record("sync-remove-record-failed", p.Name, err.Error())
	}
	owner.forget(p.Kind, p.Name)
	rec.Record("sync-removed", p.Name, p.Kind+" "+local)
	go func() { time.Sleep(300 * time.Millisecond); restart() }()
	return map[string]bool{"removed": true}, nil
}

// detachRoot is the engine's unregister, run only with the engine stopped and
// after checkRootRemovable confirmed nothing was waiting for pCloud. Windows
// turns downloaded files into ordinary files and removes cloud-only
// placeholders (their files stay in pCloud); see
// docs/test-results/2026-12-13-syncs-list.md. Tests replace it.
var detachRoot = func(ctx context.Context, engine string, r removal) error {
	out, err := exec.CommandContext(ctx, engine, "ondemand", "unregister", "--force", "--state-dir", r.StateDir, r.Local).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

var detachRetry = 2 * time.Second

// finishRemovals completes recorded removals at core start, before any engine
// starts. Unfinished ones are retried at the next start and reported.
func finishRemovals(ctx context.Context, cfg settings, rec journalRecorder) {
	rs, err := loadRemovals(home())
	if err != nil {
		rec.Record("sync-remove-failed", "", err.Error())
		return
	}
	changed := false
	var keep []removal
	for _, r := range rs {
		if r.Done {
			continue
		}
		if r.Kind == "root" && inUse(cfg, r) {
			// Added again before it was detached: the engine carries on with its state.
			changed = true
			rec.Record("sync-remove-skipped", r.Name, "added again")
			continue
		}
		var err error
		switch r.Kind {
		case "root":
			if _, serr := os.Stat(r.StateDir); errors.Is(serr, os.ErrNotExist) {
				break // never registered
			}
			for i := 0; i < 5; i++ { // the previous engine may still be exiting
				cctx, cancel := context.WithTimeout(ctx, time.Minute)
				err = detachRoot(cctx, cfg.Engine, r)
				cancel()
				if err == nil || !sleepCtx(ctx, detachRetry) {
					break
				}
			}
		case "pair":
			err = setAsideHistory(r)
		}
		changed = true
		if err != nil {
			r.Error = err.Error()
			keep = append(keep, r)
			rec.Record("sync-remove-failed", r.Name, err.Error())
			continue
		}
		rec.Record("sync-remove-done", r.Name, r.Kind)
	}
	if changed {
		if err := saveRemovals(home(), keep); err != nil {
			rec.Record("sync-remove-failed", "", err.Error())
		}
	}
}

// inUse reports whether a removed root is configured again. A removed pair's
// history is always set aside, even if a pair of that name was added again:
// its listings predate the gap.
func inUse(cfg settings, r removal) bool {
	for _, x := range cfg.Roots {
		if x.Name == r.Name {
			return true
		}
	}
	return false
}

// setAsideHistory moves a removed pair's bisync listings out of the way, so a
// pair added again under the same name starts with a new first sync. Stale
// listings would read the gap as deletions.
func setAsideHistory(r removal) error {
	src := filepath.Join(home(), "bisync", r.Name)
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	dst := filepath.Join(home(), "removed", r.Name+"-"+r.Time.UTC().Format("20060102-150405"))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.Rename(src, dst)
}
