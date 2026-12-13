package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeResult(t *testing.T, home string, r map[string]any) {
	b, _ := json.Marshal(r)
	if err := os.WriteFile(filepath.Join(home, "update-result.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestJustUpdatedShowsEachInAppUpdateOnce(t *testing.T) {
	home := t.TempDir()
	start := time.Now()
	if _, ok := justUpdated(home, start, start); ok {
		t.Fatal("no result file: nothing to show")
	}
	// Setup finishes 40 s after this tray started.
	done := start.Add(40 * time.Second)
	writeResult(t, home, map[string]any{"time": done, "version": "0.1.1", "ok": true, "in_app": true})
	if v, ok := justUpdated(home, start, done.Add(5*time.Second)); !ok || v != "0.1.1" {
		t.Fatalf("finished update not shown: %q %v", v, ok)
	}
	if _, ok := justUpdated(home, start, done.Add(10*time.Second)); ok {
		t.Fatal("shown twice")
	}
	// A tray restarted later (sign-out, crash) does not show it again.
	if _, ok := justUpdated(home, done.Add(time.Minute), done.Add(time.Minute)); ok {
		t.Fatal("shown again after a tray restart")
	}
}

func TestJustUpdatedIgnoresOtherResults(t *testing.T) {
	now := time.Now()
	cases := map[string]map[string]any{
		"failed":      {"time": now, "version": "0.1.1", "ok": false, "in_app": true},
		"rolled back": {"time": now, "version": "0.1.1", "ok": true, "rolled_back": true, "in_app": true},
		"manual run":  {"time": now, "version": "0.1.1", "ok": true}, // Setup run by hand shows its own message
		"old":         {"time": now.Add(-2 * time.Hour), "version": "0.1.0", "ok": true, "in_app": true},
	}
	for name, r := range cases {
		home := t.TempDir()
		writeResult(t, home, r)
		if _, ok := justUpdated(home, now, now); ok {
			t.Errorf("%s: dashboard opened", name)
		}
	}
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "update-result.json"), []byte("{not json"), 0o600)
	if _, ok := justUpdated(home, now, now); ok {
		t.Error("garbage result: dashboard opened")
	}
}
