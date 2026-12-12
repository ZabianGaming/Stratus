package conflicts

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOriginalName(t *testing.T) {
	cases := map[string]string{
		"report (conflict 20261212-020804).docx":     "report.docx",
		"notes (conflict local 20261212-004311).txt": "notes.txt",
		"photo.conflict1.jpg":                        "photo.jpg",
		"archive.tar.conflict2.gz":                   "archive.tar.gz",
		"README (conflict 20261212-020804)":          "README",
		"ordinary.txt":                               "",
		"my conflict notes.txt":                      "",
	}
	for in, want := range cases {
		if got := OriginalName(in); got != want {
			t.Errorf("OriginalName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFindListsConflictsWithOriginals(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "a", "x.txt"), "mine")
	write(t, filepath.Join(root, "a", "x (conflict 20261212-020804).txt"), "theirs")
	write(t, filepath.Join(root, "b.conflict1.md"), "orphan")
	write(t, filepath.Join(root, "normal.txt"), "n")
	got, err := Find([]string{root}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("found %d: %+v", len(got), got)
	}
	for _, c := range got {
		if c.Copy == filepath.Join(root, "a", "x (conflict 20261212-020804).txt") && (c.Original != filepath.Join(root, "a", "x.txt") || !c.OriginalExists) {
			t.Fatalf("bad pairing: %+v", c)
		}
	}
}

func TestResolveActions(t *testing.T) {
	root := t.TempDir()
	orig := filepath.Join(root, "x.txt")
	copy1 := filepath.Join(root, "x (conflict 20261212-020804).txt")
	write(t, orig, "mine")
	write(t, copy1, "theirs")
	recycled := []string{}
	real := recycle
	defer func() { recycle = real }()
	recycle = func(p string) error { recycled = append(recycled, p); return os.Remove(p) }

	if err := Resolve([]string{root}, copy1, UseThis); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(orig); string(b) != "theirs" {
		t.Fatalf("original now %q", b)
	}
	if len(recycled) != 1 || recycled[0] != orig {
		t.Fatalf("original not recycled: %v", recycled)
	}

	copy2 := filepath.Join(root, "x.conflict1.txt")
	write(t, copy2, "other")
	if err := Resolve([]string{root}, copy2, KeepBoth); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copy2); err == nil {
		t.Fatal("keep-both left the conflict name")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "x (copy 1).txt")); string(b) != "other" {
		t.Fatal("keep-both did not keep the copy under a plain name")
	}

	copy3 := filepath.Join(root, "x (conflict 20261212-030000).txt")
	write(t, copy3, "discard me")
	if err := Resolve([]string{root}, copy3, Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copy3); err == nil || recycled[len(recycled)-1] != copy3 {
		t.Fatal("discard did not recycle the copy")
	}
}

func TestResolveRefusesUnsafePaths(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "x (conflict 20261212-020804).txt")
	write(t, outside, "o")
	if err := Resolve([]string{root}, outside, Discard); err == nil {
		t.Fatal("resolved a file outside configured folders")
	}
	plain := filepath.Join(root, "plain.txt")
	write(t, plain, "p")
	if err := Resolve([]string{root}, plain, Discard); err == nil {
		t.Fatal("resolved a file that is not a conflict copy")
	}
	if err := Resolve([]string{root}, filepath.Join(root, "..", filepath.Base(root), "..", "x (conflict 1).txt"), Discard); err == nil {
		t.Fatal("accepted a path escaping the folder")
	}
}

// Uses the real Recycle Bin once (a temp file).
func TestRecycleBinReal(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pcs-recycle-test.txt")
	write(t, p, "x")
	if err := recycle(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("file still present after recycle")
	}
}
