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
	"pcloudsync/internal/supervisor"
)

// fakePC replaces the probes of this PC for one test.
type fakePC struct {
	official bool
	drives   []pcDrive
	inUse    map[string]bool
	winfsp   bool
	boot     time.Duration
	out      bool // no pCloud login saved
}

func (f *fakePC) install(t *testing.T) {
	t.Helper()
	o1, o2, o3, o4, o5, o6 := officialAppRunning, otherPCloudDrives, letterInUse, winfspInstalled, sinceBoot, signedOut
	t.Cleanup(func() {
		officialAppRunning, otherPCloudDrives, letterInUse, winfspInstalled, sinceBoot, signedOut = o1, o2, o3, o4, o5, o6
		warnAt = time.Time{}
	})
	officialAppRunning = func() bool { return f.official }
	otherPCloudDrives = func() []pcDrive { return f.drives }
	letterInUse = func(l string) bool { return f.inUse[strings.ToUpper(l)] }
	winfspInstalled = func() bool { return f.winfsp }
	sinceBoot = func() time.Duration { return f.boot }
	signedOut = func(string) bool { return f.out }
	warnAt = time.Time{}
}

func TestNetDriveHoldsWhilePCloudIsMountedElsewhere(t *testing.T) {
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour}
	pc.install(t)
	if why := netDriveHold("P", false); why != "" {
		t.Fatalf("nothing in the way, held: %s", why)
	}
	for _, c := range []struct {
		name string
		set  func()
		want string
	}{
		{"official app running", func() { pc.official = true }, "pCloud app is running"},
		{"official app on another letter", func() { pc.drives = []pcDrive{{"X", "pCloud Drive"}} }, "already mounted on this PC as X:"},
		{"an rclone mount of pCloud", func() { pc.drives = []pcDrive{{"R", "pcloud"}} }, "already mounted on this PC as R:"},
		{"P: in use", func() { pc.inUse["P"] = true }, "P: is in use"},
		{"WinFsp missing", func() { pc.winfsp = false }, "WinFsp is not installed"},
	} {
		pc.official, pc.drives, pc.inUse, pc.winfsp = false, nil, map[string]bool{}, true
		c.set()
		if why := netDriveHold("P", false); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q", c.name, why)
		}
	}
	// Its own letter is not "in use" to itself; another letter avoids a busy P:.
	pc.official, pc.drives, pc.inUse, pc.winfsp = false, nil, map[string]bool{"P": true}, true
	if why := netDriveHold("P", true); why != "" {
		t.Errorf("own letter: %s", why)
	}
	if why := netDriveHold("Q", false); why != "" {
		t.Errorf("free letter Q: %s", why)
	}
}

func newMountRunner() *rootRunner {
	return &rootRunner{sup: supervisor.New(supervisor.DefaultPolicy(), journalRecorder{}), rec: journalRecorder{},
		mounts: map[string]*mount.Worker{}, mErrs: map[string]string{}, mHeld: map[string]string{}, mCfg: map[string]mount.Mount{}}
}

func TestNetDriveStartsOnlyWhenNothingHoldsIt(t *testing.T) {
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour, official: true}
	pc.install(t)
	cfg := settings{Remote: "pcs", Mounts: []mount.Mount{{Name: netDriveName, Remote: "pcs:", Letter: "P"}}}
	rr := newMountRunner()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rr.startMounts(ctx, cfg, "conf", "exe")
	started := 0
	rr.mStart = func(mount.Mount) { started++; rr.mu.Lock(); delete(rr.mHeld, netDriveName); rr.mu.Unlock() }
	st := rr.mountStatus(cfg)
	if len(st) != 1 || st[0].State != "held" || !strings.Contains(st[0].Held, "pCloud app is running") {
		t.Fatalf("status %+v", st)
	}
	if len(rr.mounts) != 0 {
		t.Fatal("a held drive was started")
	}
	// Try again while the app still runs: still held, nothing started.
	if why := rr.retryMount(netDriveName); why == "" || started != 0 {
		t.Fatalf("retry while held: %q started=%d", why, started)
	}
	pc.official = false
	if why := rr.retryMount(netDriveName); why != "" || started != 1 {
		t.Fatalf("retry when clear: %q started=%d", why, started)
	}
}

func TestNetDriveWaitsAfterBootForThePCloudApp(t *testing.T) {
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: 10 * time.Second}
	pc.install(t)
	cfg := settings{Remote: "pcs", Mounts: []mount.Mount{{Name: netDriveName, Remote: "pcs:", Letter: "P"}}}
	rr := newMountRunner()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rr.startMounts(ctx, cfg, "conf", "exe")
	if st := rr.mountStatus(cfg); st[0].State != "waiting" || len(rr.mounts) != 0 {
		t.Fatalf("right after boot: %+v", st)
	}
	if why := rr.retryMount(netDriveName); !strings.Contains(why, "after Windows starts") {
		t.Fatalf("retry while waiting: %q", why)
	}
}

func TestNetDriveEnableRefusesADuplicateAndSavesOtherwise(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(`{"remote":"pcs","engine":"none","pairs":[]}`), 0o600)
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour, official: true}
	pc.install(t)
	var restarted atomic.Int32 // settingsSave restarts from its own goroutine
	nd := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() { restarted.Add(1) }}
	cfg := loadSettings()
	out, err := nd.enable(cfg, json.RawMessage(`{}`))
	if err != nil || !strings.Contains(out.(map[string]any)["held"].(string), "pCloud app is running") {
		t.Fatalf("enable with the app running: %v %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(h, "settings.json")); strings.Contains(string(b), "mounts") {
		t.Fatalf("settings changed while held: %s", b)
	}
	pc.official = false
	if _, err := nd.enable(cfg, json.RawMessage(`{"letter":"p"}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond) // settingsSave restarts the core shortly after saving
	b, _ := os.ReadFile(filepath.Join(h, "settings.json"))
	var saved settings
	json.Unmarshal(b, &saved)
	if len(saved.Mounts) != 1 || saved.Mounts[0].Letter != "P" || saved.Mounts[0].Remote != "pcs:" || restarted.Load() != 1 {
		t.Fatalf("saved %s restarted=%d", b, restarted.Load())
	}
	// Turning it off needs the confirmation, then removes it.
	cfg = loadSettings()
	if _, err := nd.disable(cfg, json.RawMessage(`{}`)); err == nil {
		t.Fatal("disabled without confirmation")
	}
	if _, err := nd.disable(cfg, json.RawMessage(`{"confirm":true}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if loadSettings().Mounts != nil && len(loadSettings().Mounts) != 0 {
		t.Fatal("still on")
	}
}

// A PC that signed in but never added a sync has no settings.json. The drive
// must turn on anyway; signed out, or with an unreadable file, it must not.
func TestNetDriveEnableWithoutAnySync(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	path := filepath.Join(h, "settings.json")
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour, out: true}
	pc.install(t)
	var restarted atomic.Int32
	nd := &netDrive{rr: newMountRunner(), rec: journalRecorder{}, restart: func() { restarted.Add(1) }}
	if _, err := nd.enable(loadSettings(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "sign in") {
		t.Fatalf("signed out: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("settings written while signed out")
	}
	pc.out = false
	if _, err := nd.enable(loadSettings(), json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	got := loadSettings()
	if got.Remote != "pcs" || len(got.Mounts) != 1 || got.Mounts[0].Remote != "pcs:" || restarted.Load() != 1 {
		t.Fatalf("saved %+v restarted=%d", got, restarted.Load())
	}
	for _, bad := range []string{`{broken`, `null`} {
		os.WriteFile(path, []byte(bad), 0o600)
		if _, err := nd.enable(settings{Remote: "pcs"}, json.RawMessage(`{}`)); err == nil {
			t.Fatalf("%s: accepted", bad)
		}
		if b, _ := os.ReadFile(path); string(b) != bad {
			t.Fatalf("an unreadable settings file was replaced: %s", b)
		}
	}
}

// The drive's process runs for a while before Windows shows the letter: until then
// the drive is starting, not mounted.
func TestDriveIsStartingUntilItsLetterExists(t *testing.T) {
	pc := &fakePC{winfsp: true, inUse: map[string]bool{}, boot: time.Hour}
	pc.install(t)
	up := supervisor.Status{State: supervisor.Running, PID: 5}
	if s := mountState(up, "p"); s != "starting" {
		t.Fatalf("process up, no letter: %q", s)
	}
	pc.inUse["P"] = true
	if s := mountState(up, "p"); s != "running" {
		t.Fatalf("letter there: %q", s)
	}
	if s := mountState(supervisor.Status{State: supervisor.Backoff}, "p"); s != "backoff" {
		t.Fatalf("between restarts: %q", s)
	}
	if s := mountState(supervisor.Status{}, "p"); s != "starting" {
		t.Fatalf("not started yet: %q", s)
	}
}

// Files left to upload from the last run count as soon as the process runs, also
// before the letter shows: turning the drive off then must still wait for them.
func TestUploadsAreCheckedWhileTheDriveStarts(t *testing.T) {
	if !mayHoldUploads(mountStatus{Name: netDriveName, State: "starting", PID: 5}) || !mayHoldUploads(mountStatus{Name: netDriveName, State: "running", PID: 5}) {
		t.Fatal("a running drive process is not asked about its uploads")
	}
	if mayHoldUploads(mountStatus{Name: netDriveName, State: "backoff"}) || mayHoldUploads(mountStatus{Name: "other", State: "running", PID: 5}) {
		t.Fatal("asked a drive that is not running")
	}
}
