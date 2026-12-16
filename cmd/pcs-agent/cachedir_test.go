package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/mount"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
)

func TestNetDriveCacheDirDefaultAndChosen(t *testing.T) {
	t.Setenv("PCS_HOME", `C:\h`)
	var s settings
	if got := netDriveCacheDir(s, "pcloud"); got != `C:\h\vfs\pcloud` {
		t.Fatalf("default %s", got)
	}
	s.Cache.NetDriveDir = `E:\Caches`
	if got := netDriveCacheDir(s, "pcloud"); got != `E:\Caches\Stratus cache\pcloud` {
		t.Fatalf("chosen %s", got)
	}
}

func TestValidateCacheDir(t *testing.T) {
	ok := t.TempDir()
	sync := filepath.Join(t.TempDir(), "Photos")
	os.MkdirAll(filepath.Join(sync, "inner"), 0o755)
	cfg := settings{Roots: []ondemand.Root{{Name: "photos", Local: sync}},
		Pairs: []pairs.Pair{{Name: "docs", Local: filepath.Join(ok, "Docs")}}}
	if _, err := validateCacheDir(ok, cfg, 256<<20); err == nil {
		t.Fatal("a folder holding a sync was accepted")
	}
	free := t.TempDir()
	if _, err := validateCacheDir(free, cfg, 256<<20); err != nil {
		t.Fatalf("a plain local folder was refused: %v", err)
	}
	for _, bad := range []string{filepath.Join(sync, "inner"), "relative", filepath.Join(free, "missing"), `\server\share\cache`} {
		if _, err := validateCacheDir(bad, cfg, 256<<20); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if _, err := validateCacheDir(free, cfg, 1<<60); err == nil {
		t.Error("a limit larger than the drive was accepted")
	}
}

func TestClearCacheTouchesOnlyStratusSubfolder(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	chosen := t.TempDir()
	mine := filepath.Join(chosen, "Stratus cache", "pcloud")
	os.MkdirAll(filepath.Join(mine, "vfs", "pcs"), 0o755)
	os.WriteFile(filepath.Join(mine, "vfs", "pcs", "cached.bin"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(chosen, "my-notes.txt"), []byte("keep me"), 0o600)
	if err := requestCacheClear(mine); err != nil {
		t.Fatal(err)
	}
	applyCacheMarkers("pcloud", mine)
	if _, err := os.Stat(filepath.Join(mine, "vfs", "pcs", "cached.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the cache was not cleared")
	}
	if b, _ := os.ReadFile(filepath.Join(chosen, "my-notes.txt")); string(b) != "keep me" {
		t.Fatal("a file next to the cache was touched")
	}
	// A marker naming anything but a Stratus cache folder is ignored.
	if err := requestCacheClear(chosen); err != nil {
		t.Fatal(err)
	}
	applyCacheMarkers("pcloud", chosen)
	if _, err := os.Stat(filepath.Join(chosen, "my-notes.txt")); err != nil {
		t.Fatal("clearing a non-Stratus folder deleted the owner's file")
	}
	// Moving: the old Stratus folder goes, nothing else.
	old := filepath.Join(h, "vfs", "pcloud")
	os.MkdirAll(old, 0o755)
	if err := noteOldCacheDir(old); err != nil {
		t.Fatal(err)
	}
	applyCacheMarkers("pcloud", mine)
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the old cache folder was not removed after a move")
	}
}

func TestNetDriveCacheChangeWaitsForUploads(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(`{"remote":"pcs","engine":"none","pairs":[],"mounts":[{"name":"pcloud","remote":"pcs:","letter":"P"}]}`), 0o600)
	var pending atomic.Int32
	pending.Store(2)
	var restarted atomic.Int32
	nd := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() { restarted.Add(1) },
		pending: func() (int, bool, error) { return int(pending.Load()), true, nil }, retryEvery: 10 * time.Millisecond}
	mb := 512
	deferred, err := nd.cacheChange(loadSettings(), cacheSettings{NetDriveMaxMB: &mb})
	if err != nil || !deferred {
		t.Fatalf("with uploads waiting: deferred=%v err=%v", deferred, err)
	}
	time.Sleep(450 * time.Millisecond)
	if restarted.Load() != 0 || loadSettings().Cache.NetDriveMaxMB != nil {
		t.Fatal("restarted or saved while files were uploading")
	}
	pending.Store(0)
	deadline := time.Now().Add(3 * time.Second)
	for restarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if restarted.Load() != 1 || loadSettings().Cache.NetDriveMaxMB == nil || *loadSettings().Cache.NetDriveMaxMB != 512 {
		t.Fatalf("after uploads finished: restarted=%d saved=%v", restarted.Load(), loadSettings().Cache.NetDriveMaxMB)
	}
}

func TestNetDriveMissingCacheLocationHolds(t *testing.T) {
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour}
	pc.install(t)
	cfg := settings{Remote: "pcs", Mounts: []mount.Mount{{Name: netDriveName, Remote: "pcs:", Letter: "P"}},
		Cache: cacheSettings{NetDriveDir: `Q:\unplugged`}}
	rr := newMountRunner()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := 0
	rr.mStartHook = func(mount.Mount) { started++ }
	rr.startMounts(ctx, cfg, "conf", "exe")
	st := rr.mountStatus(cfg)
	if started != 0 || len(st) != 1 || st[0].State != "held" || !strings.Contains(st[0].Held, `The cache location Q:\unplugged is not available`) {
		t.Fatalf("started=%d status %+v", started, st)
	}
	if why := rr.retryMount(netDriveName); !strings.Contains(why, "cache location") || started != 0 {
		t.Fatalf("retry: %q started=%d", why, started)
	}
}

func TestLegacyCacheMaxSizeBecomesDefault(t *testing.T) {
	cfg := settings{Mounts: []mount.Mount{{Name: netDriveName, Remote: "pcs:", Letter: "P", CacheMaxSize: "10G"}}}
	if got := netDriveMountSize(cfg); got != "10240M" {
		t.Fatalf("legacy 10G became %s", got)
	}
}
