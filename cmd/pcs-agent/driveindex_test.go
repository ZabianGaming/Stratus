package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Only the network drive on the fork's engine gets the saved index (fork P-14,
// ADR-0023); on the official rclone fallback, or for another drive, none.
func TestDriveIndexPathOnlyForNetworkDriveOnEngine(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	cfg := settings{Rclone: `C:\a\rclone.exe`, Engine: `C:\a\pcs-rclone.exe`}
	if p := driveIndexPath(cfg, cfg.Engine, netDriveName); p != filepath.Join(h, "index", netDriveName+".db") {
		t.Fatalf("network drive on the engine: %q", p)
	}
	if p := driveIndexPath(cfg, cfg.Rclone, netDriveName); p != "" {
		t.Fatalf("official rclone: %q", p)
	}
	if p := driveIndexPath(cfg, cfg.Engine, "other"); p != "" {
		t.Fatalf("another drive: %q", p)
	}
}

// The header store (fork P-15) is the network drive's on the engine only, in a
// folder beside the drive's cache.
func TestDriveHeaderStoreOnlyForNetworkDriveOnEngine(t *testing.T) {
	cfg := settings{Rclone: `C:\a\rclone.exe`, Engine: `C:\a\pcs-rclone.exe`}
	dir, max, fill := driveHeaderStore(cfg, cfg.Engine, netDriveName, `D:\cache\pcloud`)
	if dir != `D:\cache\pcloud-headers` || max != fmt.Sprintf("%dM", driveHeaderMB) || !fill {
		t.Fatalf("engine: %q %q %v", dir, max, fill)
	}
	off := false
	cfg.Cache.NetDriveHeaderFill = &off
	if _, _, fill := driveHeaderStore(cfg, cfg.Engine, netDriveName, `D:\cache\pcloud`); fill {
		t.Fatal("fill on although turned off")
	}
	if dir, max, _ := driveHeaderStore(cfg, cfg.Rclone, netDriveName, `D:\cache\pcloud`); dir != "" || max != "" {
		t.Fatalf("official rclone: %q %q", dir, max)
	}
	if dir, _, _ := driveHeaderStore(cfg, cfg.Engine, "other", `D:\cache\other`); dir != "" {
		t.Fatalf("another drive: %q", dir)
	}
}

// Signing out deletes the index (names of the old account's files). If a
// running drive holds it, it is deleted at the next start, before any drive.
func TestSignOutForgetsIndex(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	dir := filepath.Join(h, "index")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "pcloud.db"), []byte("x"), 0o600)
	forgetIndex()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("index left after sign-out: %v", err)
	}

	// Held open: a marker makes the next start delete it.
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "pcloud.db"), []byte("x"), 0o600)
	os.WriteFile(dir+".stale", nil, 0o600)
	clearStaleIndex()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("stale index not cleared at start: %v", err)
	}
	if _, err := os.Stat(dir + ".stale"); !os.IsNotExist(err) {
		t.Fatal("marker left behind")
	}
}

// Every sign-out deletes the old account's data on this PC: the index (file
// names) and the header store (starts and ends of its photos); while a marker
// says they could not be deleted, the drive uses neither (review I5).
func TestEverySignOutForgetsAccountData(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(`{"remote":"pcs","engine":"x"}`), 0o600)
	idx := filepath.Join(h, "index")
	hdr := headersDir(loadSettings())
	mk := func() {
		os.MkdirAll(idx, 0o700)
		os.MkdirAll(hdr, 0o700)
		os.WriteFile(filepath.Join(hdr, "f1.hdr"), []byte("x"), 0o600)
	}
	mk()
	if code := credsCmd([]string{"logout", "--yes"}); code != 0 {
		t.Fatalf("logout exit %d", code)
	}
	for _, d := range []string{idx, hdr} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatalf("%s left after the command-line sign-out", d)
		}
	}
	mk()
	os.WriteFile(idx+".stale", nil, 0o600)
	cfg := settings{Engine: `C:\a\pcs-rclone.exe`}
	if p := driveIndexPath(cfg, cfg.Engine, netDriveName); p != "" {
		t.Fatalf("index used while marked for deletion: %q", p)
	}
	if d, _, _ := driveHeaderStore(cfg, cfg.Engine, netDriveName, `D:\c\pcloud`); d != "" {
		t.Fatalf("header store used while marked for deletion: %q", d)
	}
	clearStaleIndex()
	if _, err := os.Stat(hdr); !os.IsNotExist(err) {
		t.Fatal("header store not cleared at start")
	}
}
