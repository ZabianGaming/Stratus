package winfs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestPrivateDirHasUserOnlyProtectedDACL(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	sddl := sd.String()
	user, _ := CurrentUserSID()
	if !strings.HasPrefix(sddl, "D:P") {
		t.Fatalf("DACL is not protected from inheritance: %s", sddl)
	}
	// Exactly two ACEs: the user and SYSTEM.
	if sids, err := AllowedSIDs(sd); err != nil || len(sids) != 2 || sids[0] != user || sids[1] != "S-1-5-18" {
		t.Fatalf("unexpected DACL: %s (%v, %v)", sddl, sids, err)
	}
}

func TestMkdirPrivateTightensExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "existing")
	os.Mkdir(dir, 0o755)
	if err := MkdirPrivate(dir); err != nil {
		t.Fatal(err)
	}
	sd, _ := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if strings.Count(sd.String(), "(") != 2 {
		t.Fatalf("existing dir DACL not tightened: %s", sd.String())
	}
}

func TestWriteFileAtomicReplacesContentAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.conf")
	if err := WriteFileAtomic(p, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(p, []byte("two")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "two" {
		t.Fatalf("content = %q", b)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("temp files left behind: %v", ents)
	}
}
