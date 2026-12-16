package cache

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func write(t *testing.T, p string, n int, attrs uint32) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
	if attrs != 0 {
		name, _ := windows.UTF16PtrFromString(p)
		if err := windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_ARCHIVE|attrs); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScanCountsPinnedSeparatelyAndSkipsCloudOnly(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), 100, 0)
	write(t, filepath.Join(dir, "sub", "b.txt"), 200, 0)
	write(t, filepath.Join(dir, "pinned.txt"), 400, attrPinned)
	write(t, filepath.Join(dir, "cloud.txt"), 800, windows.FILE_ATTRIBUTE_OFFLINE)
	write(t, filepath.Join(dir, ".pcs-root"), 1, 0)
	write(t, filepath.Join(dir, "x.partial"), 1600, 0)
	u, err := Scan("r", dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Downloaded != 300 || u.Pinned != 400 || len(u.Files) != 2 {
		t.Fatalf("downloaded %d pinned %d files %d; want 300, 400, 2", u.Downloaded, u.Pinned, len(u.Files))
	}
	for _, f := range u.Files {
		if f.Root != "r" || (f.Rel != "a.txt" && f.Rel != "sub/b.txt") || f.LastAccess.IsZero() {
			t.Fatalf("file %+v", f)
		}
	}
}
