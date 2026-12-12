package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBinariesLiveInAppFolderBesideLauncher(t *testing.T) {
	exe := filepath.Join(`C:\Tools\pCloud Sync`, "Stratus.exe")
	agent, tray := binaries(exe)
	if want := filepath.Join(`C:\Tools\pCloud Sync`, "app", "pcs-agent.exe"); agent != want {
		t.Fatalf("agent = %s, want %s", agent, want)
	}
	if want := filepath.Join(`C:\Tools\pCloud Sync`, "app", "pcs-tray.exe"); tray != want {
		t.Fatalf("tray = %s, want %s", tray, want)
	}
}

func TestInstalledLauncherRunsActiveVersion(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "current"), []byte("1.2.0\r\n"), 0o644)
	dir := filepath.Join(root, "versions", "1.2.0")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "pcs-agent.exe"), nil, 0o755)
	agent, tray := binaries(filepath.Join(root, "Stratus.exe"))
	if agent != filepath.Join(dir, "pcs-agent.exe") || tray != filepath.Join(dir, "pcs-tray.exe") {
		t.Fatalf("agent %s tray %s", agent, tray)
	}
}

// Regression: HideWindow made the dashboard start invisible and later show a
// blank white page when restored from the tray.
func TestStartNeverHidesChildWindows(t *testing.T) {
	if startAttr().HideWindow {
		t.Fatal("launcher must not start children with SW_HIDE")
	}
}
