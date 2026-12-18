package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Drives run on the fork's mount (stable file IDs, ADR-0023); without the fork
// build they fall back to the official rclone, saying so once.
func TestMountBinUsesEngineAndFallsBackOnce(t *testing.T) {
	dir := t.TempDir()
	engine := filepath.Join(dir, "pcs-rclone.exe")
	cfg := settings{Rclone: filepath.Join(dir, "rclone.exe"), Engine: engine}
	rr := newMountRunner()

	if bin, say := rr.mountBin(cfg); bin != cfg.Rclone || !say {
		t.Fatalf("engine missing: got %q say=%v, want the official rclone and one notice", bin, say)
	}
	if bin, say := rr.mountBin(cfg); bin != cfg.Rclone || say {
		t.Fatalf("second fallback: got %q say=%v, want no second notice", bin, say)
	}
	if err := os.WriteFile(engine, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if bin, say := rr.mountBin(cfg); bin != engine || say {
		t.Fatalf("engine present: got %q say=%v", bin, say)
	}
	if bin, _ := rr.mountBin(settings{Rclone: cfg.Rclone}); bin != cfg.Rclone {
		t.Fatalf("no engine configured: got %q", bin)
	}
}

// Only the fork's mount knows --prefetch-media (fork P-13).
func TestDrivePrefetchOnlyOnEngine(t *testing.T) {
	cfg := settings{Rclone: `C:\a\rclone.exe`, Engine: `C:\a\pcs-rclone.exe`}
	if n := drivePrefetch(cfg, cfg.Engine); n != drivePrefetchFiles {
		t.Fatalf("on the engine: %d, want %d", n, drivePrefetchFiles)
	}
	if n := drivePrefetch(cfg, cfg.Rclone); n != 0 {
		t.Fatalf("on the official rclone: %d, want 0", n)
	}
}
