package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"pcloudsync/internal/winfs"
)

// pauseBook holds which syncs the owner paused (paused.json, ADR-0014). It is
// runtime state: changing it never rewrites settings.json or restarts engines,
// and it survives agent restarts. Keys are "pair:<name>" and "root:<name>".
type pauseBook struct {
	path string
	mu   sync.Mutex
	m    map[string]time.Time
	err  error // the file was unreadable at start (treated as nothing paused)
}

func pauseKey(kind, name string) string { return kind + ":" + name }

func openPauseBook(home string) *pauseBook {
	b := &pauseBook{path: filepath.Join(home, "paused.json"), m: map[string]time.Time{}}
	data, err := os.ReadFile(b.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			b.err = err
		}
		return b
	}
	if err := json.Unmarshal(data, &b.m); err != nil {
		b.m, b.err = map[string]time.Time{}, fmt.Errorf("paused.json is unreadable: %w", err)
	}
	return b
}

func (b *pauseBook) paused(kind, name string) bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.m[pauseKey(kind, name)]
	return ok
}

// since reports when a sync was paused (zero if it is not).
func (b *pauseBook) since(kind, name string) time.Time {
	if b == nil {
		return time.Time{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[pauseKey(kind, name)]
}

// set pauses or resumes a sync and saves the book. It reports whether anything changed.
func (b *pauseBook) set(kind, name string, paused bool, now time.Time) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := pauseKey(kind, name)
	if _, was := b.m[k]; was == paused {
		return false, nil
	}
	if paused {
		b.m[k] = now
	} else {
		delete(b.m, k)
	}
	data, _ := json.MarshalIndent(b.m, "", "  ")
	if err := winfs.WriteFileAtomic(b.path, data); err != nil {
		// Keep memory and disk consistent: the change did not happen.
		if paused {
			delete(b.m, k)
		} else {
			b.m[k] = now
		}
		return false, err
	}
	return true, nil
}

// forget drops entries for syncs that no longer exist (removed with Stop).
func (b *pauseBook) forget(kind, name string) {
	b.set(kind, name, false, time.Time{})
}
