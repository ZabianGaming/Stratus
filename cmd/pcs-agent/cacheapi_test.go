package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/mount"
)

func cacheAPIRig(t *testing.T, settingsJSON string) (*cacheAPI, *atomic.Int32, *cleanRig) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(settingsJSON), 0o600)
	var restarted atomic.Int32
	nd := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() { restarted.Add(1) },
		pending: func() (int, bool, error) { return 0, true, nil }}
	r := newCleanRig(t, 2048<<20, "photos")
	return &cacheAPI{cleaner: r.c, nd: nd, rec: journalRecorder{}}, &restarted, r
}

func TestCacheSaveRefusesTooSmallAndBadLocation(t *testing.T) {
	api, restarted, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[]}`)
	for _, bad := range []string{`{"cloudfiles_max_mb":100}`, `{"netdrive_max_mb":255}`, `{"netdrive_dir":"relative\dir"}`} {
		if _, err := api.save(json.RawMessage(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if restarted.Load() != 0 || loadSettings().Cache != (cacheSettings{}) {
		t.Fatal("a refused change was saved")
	}
}

func TestCacheSaveCloudFilesAppliesWithoutRestart(t *testing.T) {
	api, restarted, r := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[]}`)
	if _, err := api.save(json.RawMessage(`{"cloudfiles_max_mb":4096}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if restarted.Load() != 0 {
		t.Fatal("changing the Cloud Files limit restarted the core")
	}
	if got := loadSettings().Cache.CloudFilesMaxMB; got == nil || *got != 4096 {
		t.Fatalf("saved %v", got)
	}
	r.c.mu.Lock()
	limit := r.c.limit
	r.c.mu.Unlock()
	if limit != 4096<<20 {
		t.Fatalf("live limit %d", limit)
	}
	// The other keys of settings.json are kept.
	if loadSettings().Remote != "pcs" {
		t.Fatal("settings lost")
	}
}

func TestCacheSaveNetDriveRestartsAndKeepsCloudFilesLimit(t *testing.T) {
	api, restarted, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[],"cache":{"cloudfiles_max_mb":1024},"mounts":[{"name":"pcloud","remote":"pcs:","letter":"P"}]}`)
	out, err := api.save(json.RawMessage(`{"netdrive_max_mb":3072}`))
	if err != nil {
		t.Fatal(err)
	}
	if out.(map[string]any)["deferred"] != false {
		t.Fatalf("out %v", out)
	}
	time.Sleep(400 * time.Millisecond)
	c := loadSettings().Cache
	if restarted.Load() != 1 || c.NetDriveMaxMB == nil || *c.NetDriveMaxMB != 3072 || c.CloudFilesMaxMB == nil || *c.CloudFilesMaxMB != 1024 {
		t.Fatalf("restarted=%d cache %+v", restarted.Load(), c)
	}
}

func TestCacheClearNeedsConfirm(t *testing.T) {
	api, _, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[]}`)
	for _, target := range []string{"cloudfiles", "netdrive"} {
		if _, err := api.clear(context.Background(), json.RawMessage(`{"target":"`+target+`"}`)); err == nil {
			t.Errorf("%s cleared without confirmation", target)
		}
	}
	if _, err := api.clear(context.Background(), json.RawMessage(`{"target":"cloudfiles","confirm":true}`)); err != nil {
		t.Fatal(err)
	}
}

func TestCacheClearNetDriveRefusedWhileUploading(t *testing.T) {
	api, restarted, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[],"mounts":[{"name":"pcloud","remote":"pcs:","letter":"P"}]}`)
	api.nd.pending = func() (int, bool, error) { return 3, true, nil }
	_, err := api.clear(context.Background(), json.RawMessage(`{"target":"netdrive","confirm":true}`))
	if err == nil || !strings.Contains(err.Error(), "Files on the network drive are still uploading. Clear cache when they finish.") {
		t.Fatalf("err %v", err)
	}
	api.nd.pending = func() (int, bool, error) { return 0, true, nil }
	if _, err := api.clear(context.Background(), json.RawMessage(`{"target":"netdrive","confirm":true}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if restarted.Load() != 1 {
		t.Fatal("the drive was not restarted to clear its cache")
	}
	if b, _ := os.ReadFile(cacheClearMarker()); !strings.HasSuffix(string(b), `vfs\pcloud`) {
		t.Fatalf("clear marker %q", b)
	}
}

func TestSettingsCheckValidatesCache(t *testing.T) {
	small := 100
	cfg := settings{Cache: cacheSettings{CloudFilesMaxMB: &small, NetDriveDir: `relative`},
		Mounts: []mount.Mount{{Name: netDriveName, Remote: "pcs:", Letter: "P"}}}
	chk := checkSettings(cfg)
	if chk["ok"] == true {
		t.Fatalf("accepted: %v", chk)
	}
	if g := strings.Join(chk["general"].([]string), " | "); !strings.Contains(g, "256 MB") || !strings.Contains(g, "cache") {
		t.Fatalf("general %q", g)
	}
}

// The header store's size and background fill (fork P-15, P-16) are cache
// settings: 4 GB and on by default; changing them restarts the drive like its
// cache size.
func TestHeaderSettingsDefaultsSaveAndRestart(t *testing.T) {
	cfg := settings{}
	if cfg.headerLimitMB() != driveHeaderMB || !cfg.headerFill() {
		t.Fatalf("defaults: %d MB, fill %v", cfg.headerLimitMB(), cfg.headerFill())
	}
	api, restarted, _ := cacheAPIRig(t, `{"remote":"pcs","engine":"none","pairs":[],"mounts":[{"name":"pcloud","remote":"pcs:","letter":"P"}]}`)
	if _, err := api.save(json.RawMessage(`{"netdrive_header_mb":100}`)); err == nil {
		t.Fatal("a 100 MB header store accepted")
	}
	if _, err := api.save(json.RawMessage(`{"netdrive_header_mb":8192,"netdrive_header_fill":false}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	got := loadSettings()
	if got.headerLimitMB() != 8192 || got.headerFill() {
		t.Fatalf("saved %d MB, fill %v", got.headerLimitMB(), got.headerFill())
	}
	if restarted.Load() == 0 {
		t.Fatal("the drive was not restarted to apply the header settings")
	}
	st, err := api.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	h, _ := st.(map[string]any)["netdrive"].(map[string]any)["headers"].(map[string]any)
	if h == nil || h["limit"] != int64(8192)<<20 || h["fill"] != false {
		t.Fatalf("status headers %v", h)
	}
}

// Cache settings can be saved before any sync or drive exists.
func TestCacheSaveWithoutSettingsFile(t *testing.T) {
	api, _, _ := cacheAPIRig(t, "")
	os.Remove(filepath.Join(home(), "settings.json"))
	if _, err := api.save(json.RawMessage(`{"netdrive_max_mb":3072}`)); err != nil {
		t.Fatal(err)
	}
	if got := loadSettings(); got.Remote != "pcs" || got.Cache.NetDriveMaxMB == nil || *got.Cache.NetDriveMaxMB != 3072 {
		t.Fatalf("saved %+v", got)
	}
}
