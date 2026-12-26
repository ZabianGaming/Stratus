package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/agentpath"
)

// Paths saved under the old data folder name still work after the move
// (ADR-0024): files waiting to upload in a moved cache are not forgotten, and
// a removed Cloud Files folder is still detached.
func TestSavedPathsFollowTheDataFolderMove(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("PCS_HOME", "")
	old := filepath.Join(base, "PcloudSync", "agent")
	oldCache := filepath.Join(old, "vfs", "pcloud")
	unuploaded(t, oldCache, "late.txt")
	if home() != old {
		t.Fatalf("home %s before the move", home())
	}
	serial := driveVolumeSerial(agentpath.IdentityHome(), netDriveName)
	noteOldCacheDir(oldCache)
	saveRemovals(home(), []removal{{Kind: "root", Name: "p", StateDir: filepath.Join(old, "engines", "p"), Time: time.Now()}})

	if moved, err := agentpath.MoveData(false); !moved || err != nil {
		t.Fatalf("moved %v err %v", moved, err)
	}
	want := filepath.Join(base, "Stratus", "agent", "vfs", "pcloud")
	if got := applyCacheMarkers("pcloud", filepath.Join(t.TempDir(), "Stratus cache", "pcloud")); !strings.EqualFold(got, want) {
		t.Fatalf("drive mounts on %s; the file waiting in %s would never upload", got, want)
	}
	if _, err := os.Stat(cacheOldDirMarker()); err != nil {
		t.Fatal("marker dropped")
	}
	rs, err := loadRemovals(home())
	if err != nil || len(rs) != 1 || rs[0].StateDir != filepath.Join(base, "Stratus", "agent", "engines", "p") {
		t.Fatalf("removals %+v %v", rs, err)
	}
	if driveVolumeSerial(agentpath.IdentityHome(), netDriveName) != serial {
		t.Fatal("the drive's identity changed; Windows would reread every file")
	}
	requestCacheClear(oldCache)
	os.WriteFile(filepath.Join(want, "vfsMeta", "pcs", "late.txt"), []byte(`{"Dirty":false}`), 0o600)
	os.Remove(cacheOldDirMarker())
	applyCacheMarkers("pcloud", want)
	if _, err := os.Stat(want); !os.IsNotExist(err) {
		t.Fatal("a Clear cache asked for before the move was lost")
	}
}
