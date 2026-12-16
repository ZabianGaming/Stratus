package ondemand

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// lastAccessDisabled reports whether NTFS last-access updates are off on this
// PC (fsutil DisableLastAccess 1 or 3).
func lastAccessDisabled(t *testing.T) bool {
	t.Helper()
	out, err := exec.Command("fsutil", "behavior", "query", "disablelastaccess").CombinedOutput()
	if err != nil {
		t.Skipf("fsutil: %v %s", err, out)
	}
	s := string(out)
	return strings.Contains(s, "= 1") || strings.Contains(s, "= 3")
}

func lastAccess(t *testing.T, p string) time.Time {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	a := fi.Sys().(*syscall.Win32FileAttributeData).LastAccessTime
	return time.Unix(0, a.Nanoseconds())
}

func setLastAccess(t *testing.T, p string, at time.Time) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(name, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	ft := windows.NsecToFiletime(at.UnixNano())
	if err := windows.SetFileTime(h, nil, &ft, nil); err != nil {
		t.Fatal(err)
	}
}

// TestOpeningADownloadedFileUpdatesLastAccess is the go/no-go check of the
// cache design (ADR-0022): the cleanup orders downloaded files by Windows'
// last-access time, so opening an already-downloaded placeholder must update
// it, and the engine's own work must not.
func TestOpeningADownloadedFileUpdatesLastAccess(t *testing.T) {
	if lastAccessDisabled(t) {
		t.Skip("last-access updates are disabled on this PC")
	}
	w, _ := startFixture(t, map[string]string{"a.bin": strings.Repeat("a", 1<<20), "b.bin": strings.Repeat("b", 1<<20)})
	a, b := filepath.Join(w.Local, "a.bin"), filepath.Join(w.Local, "b.bin")
	for _, p := range []string{a, b} {
		if _, err := os.ReadFile(p); err != nil { // hydrate
			t.Fatal(err)
		}
	}
	// Right after a download each file is read once more (observed: about 0.5 s
	// later), which sets its last-access time to the download time. Wait for it.
	time.Sleep(2 * time.Second)
	old := time.Now().Add(-72 * time.Hour)
	setLastAccess(t, a, old)
	setLastAccess(t, b, old)
	time.Sleep(2 * time.Second)
	if got := lastAccess(t, b); got.After(old.Add(time.Minute)) {
		t.Fatalf("b.bin's last-access time moved without being opened: %v", got)
	}
	start := time.Now()

	if _, err := os.ReadFile(a); err != nil { // the user opens a.bin again
		t.Fatal(err)
	}
	// Let the engine do its own work (status reads, a pass) over both files.
	for i := 0; i < 5; i++ {
		if _, err := w.Status(context.Background()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if got := lastAccess(t, a); got.Before(start.Add(-time.Minute)) {
		t.Fatalf("opening a downloaded file did not update its last-access time: %v (opened at %v)", got, start)
	}
	if got := lastAccess(t, b); got.After(start.Add(-time.Hour)) {
		t.Fatalf("b.bin was not opened but its last-access time moved to %v", got)
	}
	if dehydrated(t, a) || dehydrated(t, b) {
		t.Fatal("a file lost its data")
	}
	// Setting the time (as the cleanup tests do) must not make the file dirty.
	if err := w.Free(context.Background(), "b.bin"); err != nil {
		t.Fatalf("b.bin cannot be freed after its time was set: %v", err)
	}
}
