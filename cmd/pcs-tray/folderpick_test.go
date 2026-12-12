package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestExistingDirWalksUpToAnExistingFolder(t *testing.T) {
	base := t.TempDir()
	if got := existingDir(filepath.Join(base, "not", "yet", "created")); got != base {
		t.Fatalf("got %q, want %q", got, base)
	}
	if got := existingDir(""); got != "" {
		t.Fatalf("empty path gave %q", got)
	}
}

// Opens the real dialog, so it is opt-in (PCS_UI_TEST=1). It presses
// "Select Folder" and then, separately, Cancel through window messages.
func TestPickFolderReturnsChosenFolderAndEmptyOnCancel(t *testing.T) {
	if os.Getenv("PCS_UI_TEST") != "1" {
		t.Skip("set PCS_UI_TEST=1 to open the real folder picker")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dir := t.TempDir()
	const title = "pcs folder picker test"

	press := func(id uintptr) {
		user32 := windows.NewLazySystemDLL("user32.dll")
		tp, _ := windows.UTF16PtrFromString(title)
		for i := 0; i < 100; i++ {
			time.Sleep(100 * time.Millisecond)
			if h, _, _ := user32.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(tp))); h != 0 {
				time.Sleep(300 * time.Millisecond)
				user32.NewProc("PostMessageW").Call(h, 0x0111 /*WM_COMMAND*/, id, 0)
				return
			}
		}
	}

	go press(1) // IDOK: select the folder the dialog opened in
	got, err := pickFolder(0, title, dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(dir)) {
		t.Fatalf("picked %q, want %q", got, dir)
	}

	go press(2) // IDCANCEL
	got, err = pickFolder(0, title, dir)
	if err != nil || got != "" {
		t.Fatalf("cancel gave %q, %v", got, err)
	}
}
