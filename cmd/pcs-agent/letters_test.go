package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"pcloudsync/internal/drive"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
)

// fakeLetters stands in for the per-session DOS devices.
func fakeLetters(t *testing.T, mapped map[string]string) {
	old := letterRemove
	letterRemove = func(l, target string) error {
		cur, ok := mapped[l]
		switch {
		case !ok:
			return nil
		case cur != target:
			return fmt.Errorf("%w: mapped elsewhere", drive.ErrInUse)
		}
		delete(mapped, l)
		return nil
	}
	t.Cleanup(func() { letterRemove = old })
}

func TestLetterOfReplacedSyncIsRemoved(t *testing.T) {
	home := t.TempDir()
	mapped := map[string]string{"L": `D:\pCloud Mirror`, "M": `D:\Photos`, "Q": `D:\Elsewhere`}
	fakeLetters(t, mapped)
	b := openLetterBook(home)
	b.add("L", `D:\pCloud Mirror`)
	b.add("M", `D:\Photos`)
	b.add("Q", `D:\Old`) // since remapped by someone else

	// The mirror was replaced by a sync of another folder on L; M was removed.
	cfg := settings{Pairs: []pairs.Pair{{Name: "mirror", Local: `E:\Mirror`, Letter: "L"}}}
	removed, failed := openLetterBook(home).cleanup(cfg)
	if len(failed) != 0 {
		t.Fatalf("failed: %v", failed)
	}
	if removed["L"] != `D:\pCloud Mirror` || removed["M"] != `D:\Photos` || len(removed) != 2 {
		t.Fatalf("removed %v", removed)
	}
	if mapped["Q"] != `D:\Elsewhere` {
		t.Fatal("a letter mapped by someone else was touched")
	}
	b2 := openLetterBook(home)
	if len(b2.m) != 0 {
		t.Fatalf("record keeps %v", b2.m)
	}
}

func TestLettersInUseAreKept(t *testing.T) {
	home := t.TempDir()
	mapped := map[string]string{"L": `D:\Mirror`, "K": `D:\Docs`}
	fakeLetters(t, mapped)
	b := openLetterBook(home)
	b.add("L", `D:\Mirror`)
	b.add("K", `D:\Docs`)
	cfg := settings{Pairs: []pairs.Pair{{Name: "mirror", Local: `d:\mirror\`, Letter: "l"}},
		Roots: []ondemand.Root{{Name: "docs", Local: `D:\Docs`, Letter: "K"}}}
	if removed, _ := b.cleanup(cfg); len(removed) != 0 || len(mapped) != 2 {
		t.Fatalf("removed letters still in use: %v", removed)
	}
}

func TestFirstStartAdoptsPreviousSettingsLetters(t *testing.T) {
	home := t.TempDir()
	prev, _ := json.Marshal(settings{Pairs: []pairs.Pair{{Name: "mirror", Local: `D:\Old Mirror`, Letter: "L"}}})
	os.WriteFile(filepath.Join(home, "settings.json.bak"), prev, 0o600)
	mapped := map[string]string{"L": `D:\Old Mirror`}
	fakeLetters(t, mapped)
	cfg := settings{Roots: []ondemand.Root{{Name: "main", Local: `D:\pCloud`, Letter: "M"}}}
	if removed, _ := openLetterBook(home).cleanup(cfg); removed["L"] == "" || len(mapped) != 0 {
		t.Fatalf("stale letter from the replaced sync kept: %v", removed)
	}
}

func TestUnreadableLetterRecordRemovesNothing(t *testing.T) {
	home := t.TempDir()
	os.WriteFile(filepath.Join(home, "letters.json"), []byte("{broken"), 0o600)
	mapped := map[string]string{"L": `D:\Mirror`}
	fakeLetters(t, mapped)
	if removed, _ := openLetterBook(home).cleanup(settings{}); len(removed) != 0 || len(mapped) != 1 {
		t.Fatal("removed a letter without a readable record")
	}
}

func TestLetterRemoveErrorKeepsRecordForRetry(t *testing.T) {
	home := t.TempDir()
	old := letterRemove
	letterRemove = func(string, string) error { return errors.New("access denied") }
	t.Cleanup(func() { letterRemove = old })
	b := openLetterBook(home)
	b.add("L", `D:\Mirror`)
	if _, failed := b.cleanup(settings{}); failed["L"] == nil {
		t.Fatal("error not reported")
	}
	if openLetterBook(home).m["L"] == "" {
		t.Fatal("record dropped after a failed removal")
	}
}
