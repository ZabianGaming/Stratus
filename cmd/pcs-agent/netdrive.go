package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/creds"
	"pcloudsync/internal/mount"
	"pcloudsync/internal/winfs"
)

// Network drive (ADR-0019): the whole pCloud account as a drive letter
// (official rclone mount over WinFsp), managed from the dashboard's Network
// Drive page. It uses P: by default, like the official pCloud app, and it
// never mounts a second copy of pCloud next to another one:
//
//   - while the official pCloud app (pCloud.exe) runs, the drive is held;
//   - while any other drive is labelled as a pCloud drive, it is held;
//   - a letter in use is never taken.
//
// A held drive starts only when the owner chooses Try again. P: itself is
// never inspected (it is the official app's drive); "in use" is all Stratus
// looks at.

const netDriveName = "pcloud"

type pcDrive struct {
	Letter string `json:"letter"`
	Label  string `json:"label"`
}

// Probes of this PC, replaceable in tests.
var (
	officialAppRunning = func() bool { return processRunning("pCloud.exe") }
	otherPCloudDrives  = scanPCloudDrives
	letterInUse        = func(l string) bool {
		mask, err := windows.GetLogicalDrives()
		return err == nil && mask&(1<<(strings.ToUpper(l)[0]-'A')) != 0
	}
	winfspInstalled = func() bool {
		for _, k := range []string{`SOFTWARE\WOW6432Node\WinFsp`, `SOFTWARE\WinFsp`} {
			key, err := registry.OpenKey(registry.LOCAL_MACHINE, k, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			dir, _, err := key.GetStringValue("InstallDir")
			key.Close()
			if err == nil {
				if _, err := os.Stat(filepath.Join(dir, "bin", "winfsp-x64.dll")); err == nil {
					return true
				}
			}
		}
		return false
	}
	sinceBoot = windows.DurationSinceBoot
	// signedOut: no pCloud login is saved. Other credential errors are not
	// "signed out"; the drive reports them itself.
	signedOut = func(remote string) bool {
		store, err := credStore()
		if err == nil {
			_, err = store.Remote(remote)
		}
		return err != nil && (errorsIs(err, creds.ErrNotConfigured) || strings.Contains(err.Error(), "not configured"))
	}
)

// netDriveBootGrace: right after Windows starts, the official app may not be
// running yet. The drive waits until this long after boot before deciding,
// so it does not take P: from the official app at sign-in.
const netDriveBootGrace = 3 * time.Minute

// scanPCloudDrives lists drives whose label says pCloud, other than Stratus's
// own drive. P: is not inspected. Each label read is bounded: a disconnected
// network drive can hang the call.
func scanPCloudDrives() []pcDrive {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []pcDrive
	for i := 3; i < 26; i++ {
		l := string(rune('A' + i))
		if mask&(1<<i) == 0 || l == "P" {
			continue
		}
		root, _ := windows.UTF16PtrFromString(l + `:\`)
		switch windows.GetDriveType(root) {
		case windows.DRIVE_FIXED, windows.DRIVE_REMOVABLE, windows.DRIVE_REMOTE, windows.DRIVE_RAMDISK:
		default:
			continue
		}
		got := make(chan string, 1)
		go func() {
			label := make([]uint16, 261)
			if windows.GetVolumeInformation(root, &label[0], uint32(len(label)), nil, nil, nil, nil, 0) == nil {
				got <- windows.UTF16ToString(label)
			} else {
				got <- ""
			}
		}()
		var label string
		select {
		case label = <-got:
		case <-time.After(2 * time.Second):
		}
		if strings.Contains(strings.ToLower(label), "pcloud") && label != mount.VolumeName {
			out = append(out, pcDrive{Letter: l, Label: label})
		}
	}
	return out
}

// netDriveHold says why the network drive must not be mounted on letter now,
// or "" when it may. own is true when Stratus's drive already holds letter.
func netDriveHold(letter string, own bool) string {
	l := strings.ToUpper(letter)
	if !winfspInstalled() {
		return "WinFsp is not installed. The network drive needs it (free, from winfsp.dev); install it, then choose Try again."
	}
	if officialAppRunning() {
		return "The pCloud app is running on this PC and manages its own pCloud drive. Stratus does not mount a second copy of pCloud; quit the pCloud app first (its tray icon → Exit), then choose Try again."
	}
	if ds := otherPCloudDrives(); len(ds) > 0 {
		return fmt.Sprintf("pCloud is already mounted on this PC as %s: (%q). Stratus does not mount a second copy of pCloud; disconnect that drive first, then choose Try again.", ds[0].Letter, ds[0].Label)
	}
	if !own && letterInUse(l) {
		if l == "P" {
			return "Drive letter P: is in use on this PC (it is usually the pCloud app's drive). Choose another letter."
		}
		return fmt.Sprintf("Drive letter %s: is in use on this PC. Choose another letter.", l)
	}
	return ""
}

// netDriveWarning is shown while Stratus's drive is mounted and another
// pCloud drive or the pCloud app appeared later (for example started after
// Stratus at sign-in). The drive is not turned off by itself: files written
// to it may still be uploading.
func netDriveWarning() string {
	warnMu.Lock()
	defer warnMu.Unlock()
	if time.Since(warnAt) < 10*time.Second { // the dashboard asks every few seconds
		return warnLast
	}
	warnAt, warnLast = time.Now(), netDriveWarningNow()
	return warnLast
}

var (
	warnMu   sync.Mutex
	warnAt   time.Time
	warnLast string
)

func netDriveWarningNow() string {
	if officialAppRunning() {
		return "The pCloud app started while Stratus's network drive is mounted. Two pCloud drives on one PC can save conflicting copies of the same file: quit the pCloud app, or turn this drive off."
	}
	if ds := otherPCloudDrives(); len(ds) > 0 {
		return fmt.Sprintf("Another pCloud drive (%s:) is mounted next to Stratus's network drive. Two pCloud drives on one PC can save conflicting copies of the same file: disconnect one of them.", ds[0].Letter)
	}
	return ""
}

type netDrive struct {
	rr      *rootRunner
	rec     journalRecorder
	restart func()
	// pending reports files still uploading from the drive and whether it
	// runs (tests replace it). retryEvery paces a deferred cache change.
	pending    func() (n int, running bool, err error)
	retryEvery time.Duration
	deferFor   time.Duration // how long a deferred change may wait (default 24 h)

	mu        sync.Mutex
	cacheWait *netDriveCacheChange // a cache change waiting for uploads to finish
}

// netDriveCacheChange is the Network Drive part of a cache change. It is kept
// on disk while it waits, so a core restart does not lose it, and holds only
// the drive's fields, so a Cloud Files limit saved meanwhile is kept.
type netDriveCacheChange struct {
	NetDriveMaxMB *int      `json:"netdrive_max_mb,omitempty"`
	NetDriveDir   string    `json:"netdrive_dir"`
	Since         time.Time `json:"since"`
}

func cacheDeferredFile() string { return filepath.Join(home(), "cache-deferred.json") }

// mayHoldUploads: the drive's process runs, so it knows what is left to upload,
// also while its letter does not show yet.
func mayHoldUploads(s mountStatus) bool { return s.Name == netDriveName && s.PID != 0 }

// uploadsPending: files written to the drive that are not in pCloud yet.
func (n *netDrive) uploadsPending(cfg settings) (int, bool, error) {
	if n.pending != nil {
		return n.pending()
	}
	w := n.rr.mountWorker(netDriveName)
	if w == nil {
		return 0, false, nil
	}
	running := false
	for _, s := range n.rr.mountStatus(cfg) {
		running = running || mayHoldUploads(s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p, err := w.Pending(ctx)
	if !running {
		return 0, false, nil
	}
	return p, true, err
}

func pendingMessage(p int) string {
	return fmt.Sprintf("%d file%s written to the drive %s still uploading to pCloud", p, plural(p), map[bool]string{true: "is", false: "are"}[p == 1])
}

// cacheChange saves new Network Drive cache settings (next: the complete
// cache settings), which restarts the drive. While files are uploading from
// it the change waits on disk and is applied once they are done (ADR-0022).
func (n *netDrive) cacheChange(cfg settings, next cacheSettings) (deferred bool, err error) {
	p, running, perr := n.uploadsPending(cfg)
	if running && (perr != nil || p > 0) {
		ch := &netDriveCacheChange{NetDriveMaxMB: next.NetDriveMaxMB, NetDriveDir: next.NetDriveDir, Since: time.Now()}
		b, _ := json.Marshal(ch)
		if err := winfs.WriteFileAtomic(cacheDeferredFile(), b); err != nil {
			return false, err
		}
		n.mu.Lock()
		first := n.cacheWait == nil
		if !first {
			ch.Since = n.cacheWait.Since
		}
		n.cacheWait = ch
		n.mu.Unlock()
		if first {
			go n.waitThenApply()
		}
		return true, nil
	}
	return false, n.applyCache(cfg, next)
}

// resumeDeferred picks up, at core start, a cache change that was waiting
// before the restart, and finishes a cache move whose old folder still had
// files to upload once they are uploaded.
func (n *netDrive) resumeDeferred() {
	if b, err := os.ReadFile(cacheDeferredFile()); err == nil {
		var ch netDriveCacheChange
		if json.Unmarshal(b, &ch) == nil {
			n.mu.Lock()
			n.cacheWait = &ch
			n.mu.Unlock()
			go n.waitThenApply()
		} else {
			os.Remove(cacheDeferredFile())
		}
	}
	if b, err := os.ReadFile(cacheOldDirMarker()); err == nil {
		go n.finishMove(agentpath.Rebase(string(b)))
	}
}

func (n *netDrive) every() time.Duration {
	if n.retryEvery > 0 {
		return n.retryEvery
	}
	return 30 * time.Second
}

func (n *netDrive) waitThenApply() {
	limit := n.deferFor
	if limit == 0 {
		limit = 24 * time.Hour
	}
	for {
		time.Sleep(n.every())
		n.mu.Lock()
		ch := n.cacheWait
		n.mu.Unlock()
		if ch == nil {
			return
		}
		if time.Since(ch.Since) > limit {
			n.dropDeferred()
			n.rec.Record("cache-change-expired", netDriveName, "files on the network drive kept uploading for a day; the cache change was not applied")
			return
		}
		cfg := loadSettings()
		if p, running, err := n.uploadsPending(cfg); running && (err != nil || p > 0) {
			continue
		}
		next := cfg.Cache // the current settings, with only the drive's part replaced
		next.NetDriveMaxMB, next.NetDriveDir = ch.NetDriveMaxMB, ch.NetDriveDir
		n.dropDeferred()
		if err := n.applyCache(cfg, next); err != nil {
			n.rec.Record("cache-change-failed", netDriveName, err.Error())
		}
		return
	}
}

func (n *netDrive) dropDeferred() {
	n.mu.Lock()
	n.cacheWait = nil
	n.mu.Unlock()
	os.Remove(cacheDeferredFile())
}

// finishMove restarts the drive once the old cache folder of a move has no
// files left to upload, so the move completes (see applyCacheMarkers).
func (n *netDrive) finishMove(old string) {
	for deadline := time.Now().Add(24 * time.Hour); time.Now().Before(deadline); {
		time.Sleep(n.every())
		if _, err := os.Stat(cacheOldDirMarker()); err != nil {
			return
		}
		if p, running, err := n.uploadsPending(loadSettings()); running && err == nil && p == 0 && !cacheHasUnuploaded(old) {
			n.rec.Record("cache-move-finishing", netDriveName, "uploads finished; the network drive restarts on its new cache folder")
			n.restart()
			return
		}
	}
}

// waitingCache is the cache change waiting for uploads, if any.
func (n *netDrive) waitingCache() *netDriveCacheChange {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cacheWait
}

// applyCache writes the cache settings (the core restarts). A changed
// location leaves a marker so the old Stratus folder is removed.
func (n *netDrive) applyCache(cfg settings, next cacheSettings) error {
	if !strings.EqualFold(netDriveCacheDir(cfg, netDriveName), netDriveCacheDir(settings{Cache: next}, netDriveName)) {
		if err := noteOldCacheDir(netDriveCacheDir(cfg, netDriveName)); err != nil {
			return err
		}
	}
	return n.saveKey("cache", next)
}

func (n *netDrive) status(cfg settings) (any, error) {
	out := map[string]any{"winfsp": winfspInstalled(), "official_running": officialAppRunning(),
		"pcloud_drives": orEmpty(otherPCloudDrives()), "enabled": false}
	var free []string
	for i := 3; i < 26; i++ {
		if l := string(rune('A' + i)); !letterInUse(l) {
			free = append(free, l)
		}
	}
	out["free_letters"] = free
	for _, s := range n.rr.mountStatus(cfg) {
		if s.Name != netDriveName {
			continue
		}
		out["enabled"], out["mount"] = true, s
		if w := n.rr.mountWorker(netDriveName); w != nil && s.State == "running" {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if p, err := w.Pending(ctx); err == nil {
				out["pending"] = p
			}
			cancel()
		}
	}
	if out["enabled"] == false {
		out["hold"] = netDriveHold("P", false) // what turning it on with P: would meet
	}
	return out, nil
}

func orEmpty(d []pcDrive) []pcDrive {
	if d == nil {
		return []pcDrive{}
	}
	return d
}

// enable adds the network drive to the settings (the core restarts to apply).
// Refused, with the reason, whenever it would duplicate a pCloud drive.
func (n *netDrive) enable(cfg settings, raw json.RawMessage) (any, error) {
	var req struct {
		Letter string `json:"letter"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	l := strings.ToUpper(strings.TrimSpace(req.Letter))
	if l == "" {
		l = "P"
	}
	m := mount.Mount{Name: netDriveName, Remote: cfg.Remote + ":", Letter: l}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	for _, x := range cfg.Mounts {
		if x.Name == netDriveName {
			return nil, errors.New("the network drive is already on")
		}
	}
	if signedOut(cfg.Remote) {
		return nil, errors.New("sign in to pCloud first (Account page)")
	}
	if why := netDriveHold(l, false); why != "" {
		return map[string]any{"held": why}, nil
	}
	if err := n.saveMounts(append(append([]mount.Mount{}, cfg.Mounts...), m)); err != nil {
		return nil, err
	}
	n.rec.Record("netdrive-on", netDriveName, l+":")
	return map[string]any{"saved": true}, nil
}

// disable removes the network drive. Files written to the drive that have not
// reached pCloud yet would stay behind in its cache, so it waits for them.
func (n *netDrive) disable(cfg settings, raw json.RawMessage) (any, error) {
	if !confirmed(raw) {
		return nil, errors.New("turning the network drive off must be confirmed")
	}
	var keep []mount.Mount
	found := false
	for _, x := range cfg.Mounts {
		if x.Name == netDriveName {
			found = true
			continue
		}
		keep = append(keep, x)
	}
	if !found {
		return nil, errors.New("the network drive is not on")
	}
	p, running, err := n.uploadsPending(cfg)
	switch {
	case running && err != nil:
		return nil, errors.New("Stratus could not check whether files are still uploading from the drive; try again in a minute")
	case p > 0:
		return nil, fmt.Errorf("%s; try again when %s done", pendingMessage(p), map[bool]string{true: "it is", false: "they are"}[p == 1])
	}
	if keep == nil {
		keep = []mount.Mount{}
	}
	if err := n.saveMounts(keep); err != nil {
		return nil, err
	}
	n.rec.Record("netdrive-off", netDriveName, "")
	return map[string]any{"saved": true}, nil
}

// retry starts a held network drive if nothing holds it any more.
func (n *netDrive) retry() (any, error) {
	if why := n.rr.retryMount(netDriveName); why != "" {
		return map[string]any{"held": why}, nil
	}
	return map[string]any{"started": true}, nil
}

// saveMounts rewrites only "mounts" in settings.json and applies it through
// the same checked path as the dashboard's settings-save.
func (n *netDrive) saveMounts(ms []mount.Mount) error { return n.saveKey("mounts", ms) }

// saveKey rewrites one top-level key of settings.json through settingsSave.
func (n *netDrive) saveKey(key string, v any) error {
	_, cur, err := readSettingsFile()
	if err != nil {
		return err
	}
	cur[key] = v
	raw, _ := json.Marshal(cur)
	_, err = settingsSave(raw, n.rec, n.restart)
	return err
}
