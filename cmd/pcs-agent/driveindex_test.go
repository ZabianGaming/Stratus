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
