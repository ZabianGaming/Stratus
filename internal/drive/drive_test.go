package drive

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func freeLetter(t *testing.T) string {
	t.Helper()
	for c := 'Z'; c >= 'H'; c-- {
		l := string(c)
		if _, err := Target(l); errors.Is(err, ErrNotMapped) {
			return l
		}
	}
	t.Skip("no free drive letter")
	return ""
}

func TestEnsureMapsIdempotentlyAndRemoves(t *testing.T) {
	l := freeLetter(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "marker.txt"), []byte("x"), 0o600)
	if err := Ensure(l, dir); err != nil {
		t.Fatal(err)
	}
	defer Remove(l, dir)
	if _, err := os.Stat(l + `:\marker.txt`); err != nil {
		t.Fatalf("mapped letter does not show the target: %v", err)
	}
	if err := Ensure(l, dir); err != nil {
		t.Fatalf("second Ensure not idempotent: %v", err)
	}
	if err := Remove(l, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Target(l); !errors.Is(err, ErrNotMapped) {
		t.Fatalf("letter still mapped after Remove: %v", err)
	}
}

func TestEnsureRefusesLetterMappedElsewhere(t *testing.T) {
	l := freeLetter(t)
	a, b := t.TempDir(), t.TempDir()
	if err := Ensure(l, a); err != nil {
		t.Fatal(err)
	}
	defer Remove(l, a)
	if err := Ensure(l, b); !errors.Is(err, ErrInUse) {
		t.Fatalf("remapped a letter in use: %v", err)
	}
	if err := Remove(l, b); !errors.Is(err, ErrInUse) {
		t.Fatalf("removed a mapping that points elsewhere: %v", err)
	}
	if got, _ := Target(l); !samePath(got, a) {
		t.Fatalf("mapping changed to %q", got)
	}
}

func TestEnsureRefusesRealVolume(t *testing.T) {
	if err := Ensure("C", t.TempDir()); !errors.Is(err, ErrInUse) {
		t.Fatalf("took over C: %v", err)
	}
}

func TestEnsureRejectsBadInput(t *testing.T) {
	for _, l := range []string{"", "1", "AB", "c:"} {
		if err := Ensure(l, t.TempDir()); err == nil {
			t.Errorf("accepted letter %q", l)
		}
	}
	if err := Ensure("Q", "relative\\path"); err == nil {
		t.Error("accepted relative target")
	}
	if err := Ensure("Q", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("accepted missing target")
	}
}
