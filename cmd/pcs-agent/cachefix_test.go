package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/cache"
	"pcloudsync/internal/ondemand"
)

// unuploaded writes a cache entry rclone has not uploaded yet (vfsMeta Dirty).
func unuploaded(t *testing.T, cacheDir, rel string) {
	t.Helper()
	data := filepath.Join(cacheDir, "vfs", "pcs", rel)
	meta := filepath.Join(cacheDir, "vfsMeta", "pcs", rel)
	os.MkdirAll(filepath.Dir(data), 0o755)
	os.MkdirAll(filepath.Dir(meta), 0o755)
	os.WriteFile(data, []byte("written to P: and not uploaded"), 0o600)
	os.WriteFile(meta, []byte(`{"ModTime":"2026-12-16T10:00:00Z","Size":30,"Dirty":true}`), 0o600)
}

const ndSettings = `{"remote":"pcs","engine":"none","pairs":[],"mounts":[{"name":"pcloud","remote":"pcs:","letter":"P"}]}`

// C1: a drive that is on but not running (held, crashed) may still hold
// files that were never uploaded: Clear cache must not delete them.
func TestClearCacheRefusedWhileUnuploadedFilesWait(t *testing.T) {
	api, _, _ := cacheAPIRig(t, ndSettings)
	api.nd.pending = func() (int, bool, error) { return 0, false, nil } // not running
	dir := netDriveCacheDir(loadSettings(), netDriveName)
	unuploaded(t, dir, "notes.txt")
	_, err := api.clear(context.Background(), json.RawMessage(`{"target":"netdrive","confirm":true}`))
	if err == nil || !strings.Contains(err.Error(), "waiting to upload") {
		t.Fatalf("err %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vfs", "pcs", "notes.txt")); err != nil {
		t.Fatal("a file that was never uploaded was deleted")
	}
	// Clean cache, drive not running: cleared.
	os.WriteFile(filepath.Join(dir, "vfsMeta", "pcs", "notes.txt"), []byte(`{"Dirty":false}`), 0o600)
	if _, err := api.clear(context.Background(), json.RawMessage(`{"target":"netdrive","confirm":true}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("clean cache not cleared")
	}
}

// C1: moving the cache while unuploaded files wait in the old folder is refused.
func TestCacheMoveRefusedWhileUnuploadedFilesWait(t *testing.T) {
	api, restarted, _ := cacheAPIRig(t, ndSettings)
	api.nd.pending = func() (int, bool, error) { return 0, false, nil }
	unuploaded(t, netDriveCacheDir(loadSettings(), netDriveName), "a.txt")
	_, err := api.save(json.RawMessage(`{"netdrive_dir":` + jsonString(t.TempDir()) + `}`))
	if err == nil || !strings.Contains(err.Error(), "waiting to upload") {
		t.Fatalf("err %v", err)
	}
	time.Sleep(400 * time.Millisecond)
	if restarted.Load() != 0 || loadSettings().Cache.NetDriveDir != "" {
		t.Fatal("moved anyway")
	}
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

// I3: files written in the moment between the check and the restart are kept.
func TestMarkersKeepUnuploadedFiles(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	cur := filepath.Join(h, "vfs", "pcloud")
	unuploaded(t, cur, "late.txt")
	requestCacheClear(cur)
	if got := applyCacheMarkers("pcloud", cur); !strings.EqualFold(got, cur) {
		t.Fatalf("mount dir %s", got)
	}
	if _, err := os.Stat(filepath.Join(cur, "vfs", "pcs", "late.txt")); err != nil {
		t.Fatal("clear deleted a file waiting to upload")
	}
	// A move whose old folder still holds such a file mounts on the old folder.
	newDir := filepath.Join(t.TempDir(), "Stratus cache", "pcloud")
	noteOldCacheDir(cur)
	if got := applyCacheMarkers("pcloud", newDir); !strings.EqualFold(got, cur) {
		t.Fatalf("mounted on %s, want the old folder until its uploads finish", got)
	}
	if _, err := os.Stat(cacheOldDirMarker()); err != nil {
		t.Fatal("the move marker was dropped; the move would never complete")
	}
	// Once uploaded, the move completes.
	os.WriteFile(filepath.Join(cur, "vfsMeta", "pcs", "late.txt"), []byte(`{"Dirty":false}`), 0o600)
	if got := applyCacheMarkers("pcloud", newDir); !strings.EqualFold(got, newDir) {
		t.Fatalf("mounted on %s after uploads finished", got)
	}
	if _, err := os.Stat(cur); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old folder kept after a clean move")
	}
}

// Unreadable metadata counts as not uploaded (fail closed).
func TestUnreadableCacheMetaCountsAsUnuploaded(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "vfsMeta", "pcs"), 0o755)
	os.WriteFile(filepath.Join(d, "vfsMeta", "pcs", "x"), []byte("{not json"), 0o600)
	if !cacheHasUnuploaded(d) {
		t.Fatal("unreadable metadata treated as uploaded")
	}
}

// C2: a cache location reached through a sync's drive letter or a junction is refused.
func TestValidateCacheDirRejectsSyncLettersAndJunctions(t *testing.T) {
	syncDir := t.TempDir()
	cfg := settings{Roots: []ondemand.Root{{Name: "photos", Local: syncDir, Letter: "S"}}}
	if _, err := validateCacheDir(`S:\`, cfg, 256<<20, false); err == nil || !strings.Contains(err.Error(), "S:") {
		t.Fatalf("a sync's drive letter was accepted: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, syncDir).CombinedOutput(); err != nil {
		t.Skipf("mklink: %v %s", err, out)
	}
	if _, err := validateCacheDir(link, cfg, 256<<20, false); err == nil {
		t.Fatal("a junction into a synced folder was accepted")
	}
}

// M2: a parent of a sync is fine: the cache goes to <dir>\Stratus cache\<drive>.
func TestValidateCacheDirAllowsAParentOfASync(t *testing.T) {
	parent := t.TempDir()
	cfg := settings{Roots: []ondemand.Root{{Name: "photos", Local: filepath.Join(parent, "Photos")}}}
	if _, err := validateCacheDir(parent, cfg, 256<<20, false); err != nil {
		t.Fatalf("parent of a sync refused: %v", err)
	}
}

// M1: the status check does not write into the chosen folder.
func TestCacheStatusDoesNotWriteIntoChosenFolder(t *testing.T) {
	chosen := t.TempDir()
	api, _, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[],"cache":{"netdrive_dir":`+jsonString(chosen)+`}}`)
	for i := 0; i < 3; i++ {
		if _, err := api.status(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if es, _ := os.ReadDir(chosen); len(es) != 0 {
		t.Fatalf("status wrote into the chosen folder: %v", es)
	}
}

// I4: an unplugged cache drive does not block other settings changes.
func TestSettingsSaveWorksWhileCacheDriveUnplugged(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(`{"remote":"pcs","engine":"none","pairs":[],"cache":{"netdrive_dir":"Q:\\unplugged"}}`), 0o600)
	if chk := checkSettings(loadSettings()); chk["ok"] != true {
		t.Fatalf("saved unavailable location blocks saves: %v", chk)
	}
	cfg := loadSettings()
	cfg.Cache.NetDriveDir = `Q:\other`
	if chk := checkSettings(cfg); chk["ok"] == true {
		t.Fatal("a newly chosen unavailable location was accepted")
	}
}

// I1, I2: a deferred change survives a core restart and keeps a Cloud Files
// limit saved after it.
func TestDeferredCacheChangeSurvivesRestartAndKeepsLaterCloudFilesLimit(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(ndSettings), 0o600)
	var pending atomic.Int32
	pending.Store(1)
	busy := func() (int, bool, error) { return int(pending.Load()), true, nil }
	nd1 := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() {}, pending: busy, retryEvery: time.Hour}
	mb := 512
	if d, err := nd1.cacheChange(loadSettings(), cacheSettings{NetDriveMaxMB: &mb}); err != nil || !d {
		t.Fatalf("deferred=%v err=%v", d, err)
	}
	cf := 4096
	if err := writeSettingsKey("cache", cacheSettings{CloudFilesMaxMB: &cf}); err != nil {
		t.Fatal(err)
	}
	// The core restarts: a new netDrive picks the waiting change up from disk.
	var restarted atomic.Int32
	nd2 := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() { restarted.Add(1) }, pending: busy, retryEvery: 10 * time.Millisecond}
	nd2.resumeDeferred()
	if nd2.waitingCache() == nil {
		t.Fatal("the waiting change was lost on restart")
	}
	pending.Store(0)
	deadline := time.Now().Add(3 * time.Second)
	for restarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(400 * time.Millisecond)
	c := loadSettings().Cache
	if restarted.Load() != 1 || c.NetDriveMaxMB == nil || *c.NetDriveMaxMB != 512 || c.CloudFilesMaxMB == nil || *c.CloudFilesMaxMB != 4096 {
		t.Fatalf("restarted=%d cache %+v", restarted.Load(), c)
	}
	if nd2.waitingCache() != nil {
		t.Fatal("still shown as waiting after it applied")
	}
}

// I1: a change that cannot apply within its time is dropped visibly, and a
// new change can wait again.
func TestDeferredCacheChangeExpires(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(ndSettings), 0o600)
	nd := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() {},
		pending: func() (int, bool, error) { return 1, true, nil }, retryEvery: 5 * time.Millisecond, deferFor: 50 * time.Millisecond}
	mb := 512
	nd.cacheChange(loadSettings(), cacheSettings{NetDriveMaxMB: &mb})
	time.Sleep(300 * time.Millisecond)
	if nd.waitingCache() != nil {
		t.Fatal("an expired change is still shown as waiting")
	}
	if _, err := os.Stat(cacheDeferredFile()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired change still on disk")
	}
	if d, _ := nd.cacheChange(loadSettings(), cacheSettings{NetDriveMaxMB: &mb}); !d || nd.waitingCache() == nil {
		t.Fatal("a new change cannot wait after one expired")
	}
}

// M3: a folder whose engine is down is skipped for that check.
func TestCleanerSkipsFoldersWhoseEngineIsDown(t *testing.T) {
	r := newCleanRig(t, 1000, "photos", "docs")
	r.add("photos", "old.jpg", 900, 96*time.Hour)
	r.add("docs", "a.pdf", 300, time.Hour)
	roots := r.c.roots()
	for i := range roots {
		if roots[i].Name == "photos" {
			roots[i].Counter = func(context.Context) (int64, error) { return 0, errors.New("engine not running") }
		}
	}
	r.c.roots = func() []cleanRoot { return roots }
	r.run(t)
	time.Sleep(60 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.freed) != 0 {
		t.Fatalf("freed %v: the down folder's files were counted (1200 > 950)", r.freed)
	}
	if rep := r.c.Last(); rep.Downloaded != 300 {
		t.Fatalf("downloaded %d, want only the running folder's 300", rep.Downloaded)
	}
}

var _ = cache.Low
