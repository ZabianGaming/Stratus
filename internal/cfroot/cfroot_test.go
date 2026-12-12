package cfroot

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUnregisteredFolderIsFree(t *testing.T) {
	info, err := Lookup(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if info.Registered {
		t.Fatalf("fresh temp folder reported as sync root: %+v", info)
	}
}

func TestCheckCandidateRejectsDriveRootsAndMissing(t *testing.T) {
	if err := CheckCandidate(`C:\`); err == nil {
		t.Error("drive root accepted as sync root")
	}
	if err := CheckCandidate(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("a not-yet-created folder under a free parent should be acceptable: %v", err)
	}
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o600)
	if err := CheckCandidate(f); err == nil {
		t.Error("a file accepted as sync root")
	}
}

// TestDetectsRcloneRoot needs a running engine; it is exercised by the agent
// e2e test (TestAgentRunsOndemandRoot), which registers a real root.

// Read-only: queries OneDrive's registration; never creates anything there.
func TestRejectsFolderInsideOneDrive(t *testing.T) {
	od := os.Getenv("OneDrive")
	if od == "" {
		t.Skip("OneDrive not configured")
	}
	info, err := Lookup(od)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Registered {
		t.Skip("OneDrive folder is not a registered sync root on this machine")
	}
	t.Logf("OneDrive provider %q", info.Provider)
	if info.IsOurs() {
		t.Fatal("OneDrive root reported as ours")
	}
	if err := CheckCandidate(filepath.Join(od, "pcs-would-be-root")); err == nil {
		t.Fatal("folder inside OneDrive accepted as sync root")
	}
}
