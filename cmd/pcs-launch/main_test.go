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
