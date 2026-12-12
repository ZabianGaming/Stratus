package main

import (
	"path/filepath"
	"testing"
)

func TestBinariesLiveInAppFolderBesideLauncher(t *testing.T) {
	exe := filepath.Join(`C:\Tools\pCloud Sync`, "pCloud Sync.exe")
	agent, tray := binaries(exe)
	if want := filepath.Join(`C:\Tools\pCloud Sync`, "app", "pcs-agent.exe"); agent != want {
		t.Fatalf("agent = %s, want %s", agent, want)
	}
	if want := filepath.Join(`C:\Tools\pCloud Sync`, "app", "pcs-tray.exe"); tray != want {
		t.Fatalf("tray = %s, want %s", tray, want)
	}
}

// Regression: HideWindow made the dashboard start invisible and later show a
// blank white page when restored from the tray.
func TestStartNeverHidesChildWindows(t *testing.T) {
	if startAttr().HideWindow {
		t.Fatal("launcher must not start children with SW_HIDE")
	}
}
