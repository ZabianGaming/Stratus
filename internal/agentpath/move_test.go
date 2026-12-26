package agentpath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func TestHomeUsesOldDataUntilMoved(t *testing.T) {
	b := t.TempDir()
	if got := homeIn(b); got != filepath.Join(b, "Stratus", "agent") {
		t.Fatalf("fresh PC: %s", got)
	}
	write(t, filepath.Join(b, "PcloudSync", "agent", "settings.json"), "s")
	os.MkdirAll(filepath.Join(b, "Stratus", "sandbox"), 0o755) // no agent data
	if got := homeIn(b); got != filepath.Join(b, "PcloudSync", "agent") {
		t.Fatalf("not moved yet: %s", got)
	}
}

func TestMoveDataAndLinkForOlderVersion(t *testing.T) {
	b := t.TempDir()
	old, cur := filepath.Join(b, "PcloudSync"), filepath.Join(b, "Stratus")
	write(t, filepath.Join(old, "agent", "settings.json"), "s")
	write(t, filepath.Join(old, "webview", "x"), "w")
	moved, err := moveIn(b, true)
	if err != nil || !moved {
		t.Fatalf("moved %v err %v", moved, err)
	}
	if homeIn(b) != filepath.Join(cur, "agent") || read(filepath.Join(cur, "agent", "settings.json")) != "s" || read(filepath.Join(cur, "webview", "x")) != "w" {
		t.Fatal("data is not in the new folder")
	}
	// After a rollback an older version reads and writes through the old name.
	if !linksTo(old, cur) || read(filepath.Join(old, "agent", "settings.json")) != "s" {
		t.Fatal("the old name does not lead to the data")
	}
	n, _ := windows.UTF16PtrFromString(old)
	if a, _ := windows.GetFileAttributes(n); a&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
		t.Error("the link is not hidden")
	}
	write(t, filepath.Join(old, "agent", "settings.json"), "s2")
	if moved, err := moveIn(b, true); moved || err != nil || !linksTo(old, cur) {
		t.Fatalf("second start: moved %v err %v", moved, err)
	}
	// No older version left: the link goes, the data stays.
	if _, err := moveIn(b, false); err != nil {
		t.Fatal(err)
	}
	if exists(old) || read(filepath.Join(cur, "agent", "settings.json")) != "s2" {
		t.Fatal("removing the link went wrong")
	}
}

func TestMoveWithoutOlderVersionLeavesNoOldFolder(t *testing.T) {
	b := t.TempDir()
	write(t, filepath.Join(b, "PcloudSync", "agent", "settings.json"), "s")
	if moved, err := moveIn(b, false); !moved || err != nil {
		t.Fatalf("moved %v err %v", moved, err)
	}
	if exists(filepath.Join(b, "PcloudSync")) {
		t.Fatal("old folder left behind")
	}
}

// A file in use (Setup runs from inside the folder during an update): nothing
// moves, the old folder stays in use, and the next start moves it.
func TestMoveBlockedByOpenFileRetriesNextStart(t *testing.T) {
	b := t.TempDir()
	p := filepath.Join(b, "PcloudSync", "agent", "updates", "setup.exe")
	write(t, p, "x")
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	moved, err := moveIn(b, true)
	f.Close()
	if moved || err == nil {
		t.Fatalf("moved %v err %v with a file open", moved, err)
	}
	if homeIn(b) != filepath.Join(b, "PcloudSync", "agent") || read(p) != "x" {
		t.Fatal("old folder not usable after a failed move")
	}
	if moved, err := moveIn(b, true); !moved || err != nil {
		t.Fatalf("next start: moved %v err %v", moved, err)
	}
}

func TestBothFoldersWithDataAreLeftAlone(t *testing.T) {
	b := t.TempDir()
	o, c := filepath.Join(b, "PcloudSync", "agent", "settings.json"), filepath.Join(b, "Stratus", "agent", "settings.json")
	write(t, o, "old")
	write(t, c, "new")
	if _, err := moveIn(b, true); !errors.Is(err, ErrBoth) {
		t.Fatalf("err %v", err)
	}
	if read(o) != "old" || read(c) != "new" || homeIn(b) != filepath.Dir(c) {
		t.Fatal("data changed")
	}
}

func TestStrayOldFolderIsCleanedUp(t *testing.T) {
	b := t.TempDir()
	write(t, filepath.Join(b, "Stratus", "agent", "settings.json"), "new")
	write(t, filepath.Join(b, "Stratus", "webview", "x"), "new")
	write(t, filepath.Join(b, "PcloudSync", "agent", "running-tray.txt"), "tray")
	write(t, filepath.Join(b, "PcloudSync", "webview", "x"), "stray")
	if _, err := moveIn(b, false); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(b, "PcloudSync")) || read(filepath.Join(b, "Stratus", "webview", "x")) != "new" {
		t.Fatal("stray folder kept or new data replaced")
	}
}

func TestOwnersOwnLinkIsLeftAlone(t *testing.T) {
	b, other := t.TempDir(), t.TempDir()
	write(t, filepath.Join(other, "agent", "settings.json"), "s")
	old := filepath.Join(b, "PcloudSync")
	if err := makeLink(old, other); err != nil {
		t.Fatal(err)
	}
	if moved, err := moveIn(b, false); moved || err != nil || !linksTo(old, other) {
		t.Fatalf("moved %v err %v", moved, err)
	}
	if homeIn(b) != filepath.Join(old, "agent") {
		t.Fatal("data behind the owner's link is not used")
	}
}

func TestLongPathHistoryIsRenamed(t *testing.T) {
	b := t.TempDir()
	canon := func(dir string) string {
		out := []rune{}
		for _, c := range filepath.Join(b, dir, "agent", "links", "pcslphotos") {
			if c == '\\' || c == ':' || c == ' ' {
				c = '_'
			}
			out = append(out, c)
		}
		return string(out) + "..pcs_Photos.path1.lst"
	}
	dir := filepath.Join(b, "PcloudSync", "agent", "bisync", "photos")
	write(t, filepath.Join(dir, canon("PcloudSync")), "history")
	write(t, filepath.Join(dir, "D__Short..pcs_Photos.path1.lst"), "short")
	if _, err := moveIn(b, false); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(b, "Stratus", "agent", "bisync", "photos")
	if read(filepath.Join(dir, canon("Stratus"))) != "history" || read(filepath.Join(dir, "D__Short..pcs_Photos.path1.lst")) != "short" {
		t.Fatal("sync history lost")
	}
}

func TestRebaseSavedPaths(t *testing.T) {
	b := t.TempDir()
	old, cur := filepath.Join(b, "PcloudSync", "agent"), filepath.Join(b, "Stratus", "agent")
	write(t, filepath.Join(old, "settings.json"), "s")
	saved := filepath.Join(old, "vfs", "pcloud")
	if got := rebaseIn(b, saved); got != saved {
		t.Fatalf("before the move: %s", got)
	}
	if _, err := moveIn(b, false); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		saved:         filepath.Join(cur, "vfs", "pcloud"),
		old:           cur,
		old + "-x":    old + "-x",
		`E:\Cache\pc`: `E:\Cache\pc`,
	} {
		if got := rebaseIn(b, in); got != want {
			t.Errorf("%s -> %s, want %s", in, got, want)
		}
	}
}

func TestSeparateHomeIsNeverMoved(t *testing.T) {
	b := t.TempDir()
	t.Setenv("LOCALAPPDATA", b)
	t.Setenv("PCS_HOME", filepath.Join(b, "test"))
	write(t, filepath.Join(b, "PcloudSync", "agent", "settings.json"), "s")
	if moved, err := MoveData(true); moved || err != nil || !exists(filepath.Join(b, "PcloudSync", "agent")) {
		t.Fatalf("a test home moved the real data: %v %v", moved, err)
	}
	if IdentityHome() != filepath.Join(b, "test") {
		t.Fatal("a test home needs its own identity")
	}
	t.Setenv("PCS_HOME", "")
	if IdentityHome() != filepath.Join(b, "PcloudSync", "agent") {
		t.Fatal("the drive's identity changed with the folder name")
	}
}
