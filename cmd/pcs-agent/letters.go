package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"pcloudsync/internal/drive"
	"pcloudsync/internal/winfs"
)

// letterBook records the drive letters this agent mapped (letters.json:
// letter -> folder), so a letter whose sync was removed or replaced can be
// removed again (ADR-0014). Only recorded letters that still point at the
// recorded folder are ever removed.
type letterBook struct {
	path string
	mu   sync.Mutex
	m    map[string]string
}

// letterRemove is drive.Remove; tests replace it.
var letterRemove = drive.Remove

func openLetterBook(home string) *letterBook {
	b := &letterBook{path: filepath.Join(home, "letters.json"), m: map[string]string{}}
	data, err := os.ReadFile(b.path)
	if err == nil {
		if json.Unmarshal(data, &b.m) != nil {
			b.m = nil // unreadable: never remove anything (fail closed)
		}
		return b
	}
	// No record yet (first start of a version with this book): adopt the letters
	// of the previous settings, which this agent mapped before it kept a record.
	if prev, err := os.ReadFile(filepath.Join(home, "settings.json.bak")); err == nil {
		var s settings
		if json.Unmarshal(prev, &s) == nil {
			for l, t := range wantedLetters(s) {
				b.m[l] = t
			}
		}
	}
	return b
}

// wantedLetters maps each letter in the settings to its folder.
func wantedLetters(cfg settings) map[string]string {
	out := map[string]string{}
	for _, r := range cfg.Roots {
		if r.Letter != "" {
			out[strings.ToUpper(r.Letter)] = r.Local
		}
	}
	for _, p := range cfg.Pairs {
		if p.Letter != "" {
			out[strings.ToUpper(p.Letter)] = p.Local
		}
	}
	return out
}

// cleanup removes recorded letters that the settings no longer use for the
// same folder. It returns what it removed (letter -> folder) and the letters
// it could not remove.
func (b *letterBook) cleanup(cfg settings) (removed map[string]string, failed map[string]error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	removed, failed = map[string]string{}, map[string]error{}
	if b.m == nil {
		return
	}
	want := wantedLetters(cfg)
	for l, t := range b.m {
		if w, ok := want[l]; ok && strings.EqualFold(filepath.Clean(w), filepath.Clean(t)) {
			continue
		}
		err := letterRemove(l, t)
		switch {
		case err == nil:
			removed[l] = t
			delete(b.m, l)
		case errors.Is(err, drive.ErrInUse):
			delete(b.m, l) // points elsewhere now: no longer ours, never touched
		default:
			failed[l] = err // keep the record and try again at the next start
		}
	}
	b.save()
	return
}

// add records a letter the agent mapped.
func (b *letterBook) add(letter, folder string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		return
	}
	b.m[strings.ToUpper(letter)] = folder
	b.save()
}

func (b *letterBook) save() {
	data, _ := json.MarshalIndent(b.m, "", "  ")
	winfs.WriteFileAtomic(b.path, data)
}
