package install

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/ipc"
	"pcloudsync/internal/release"
)

// Options controls one install, update, rollback or uninstall.
type Options struct {
	Layout Layout
	System System
	// StopEverywhere also stops Stratus processes outside the install root
	// (an older install or the development app folder). Setup sets it.
	StopEverywhere bool
	Log            func(string)
	// Hooks for tests; defaults use the logon tasks and the agent pipe.
	Start  func() error
	Health func(ctx context.Context) error
	// HealthTimeout bounds the post-start check (default 90 s).
	HealthTimeout time.Duration
}

func (o *Options) log(format string, a ...any) {
	if o.Log != nil {
		o.Log(fmt.Sprintf(format, a...))
	}
}

func (o *Options) start() error {
	if o.Start != nil {
		return o.Start()
	}
	return o.System.StartAgent()
}

func (o *Options) health() error {
	t := o.HealthTimeout
	if t <= 0 {
		t = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), t)
	defer cancel()
	if o.Health != nil {
		return o.Health(ctx)
	}
	return AgentHealthy(ctx, 15*time.Second)
}

// AgentHealthy waits until the agent answers on its pipe and its core keeps
// the same PID for stable (a core that crash-loops changes PID).
func AgentHealthy(ctx context.Context, stable time.Duration) error {
	pipe, err := agentpath.Pipe()
	if err != nil {
		return err
	}
	var pid int
	var since time.Time
	for {
		var st struct {
			PID int `json:"pid"`
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := ipc.Call(cctx, pipe, "status", nil, &st)
		cancel()
		switch {
		case err != nil || st.PID == 0:
			pid = 0
		case st.PID != pid:
			pid, since = st.PID, time.Now()
		case time.Since(since) >= stable:
			return nil
		}
		select {
		case <-ctx.Done():
			if pid == 0 {
				return errors.New("the new version's agent did not answer")
			}
			return errors.New("the new version's agent kept restarting")
		case <-time.After(time.Second):
		}
	}
}

// Result describes what Install did.
type Result struct {
	Version    string
	Previous   string
	RolledBack bool
}

func randSuffix() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// extract writes the payload into dir and verifies it against its files.json.
func extract(zr *zip.Reader, dir string) (*Files, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || f.Name != filepath.Base(f.Name) || strings.ContainsAny(f.Name, `\/:`) {
			return nil, fmt.Errorf("%w: unexpected payload entry %q", ErrDamaged, f.Name)
		}
		src, err := f.Open()
		if err != nil {
			return nil, err
		}
		dst, err := os.OpenFile(filepath.Join(dir, f.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			src.Close()
			return nil, err
		}
		_, err = io.Copy(dst, src)
		src.Close()
		if cerr := dst.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, err
		}
	}
	files, err := ReadFiles(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	for _, f := range zr.File {
		if _, listed := files.Files[f.Name]; !listed && f.Name != FilesName {
			return nil, fmt.Errorf("%w: payload file %q is not in %s", ErrDamaged, f.Name, FilesName)
		}
	}
	if _, ok := files.Files[LauncherName]; !ok {
		return nil, fmt.Errorf("%w: payload has no %s", ErrDamaged, LauncherName)
	}
	return files, files.Verify(dir)
}

func dirSizeKB(dir string) uint32 {
	var n int64
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			n += fi.Size()
		}
		return nil
	})
	return uint32(n / 1024)
}

// placeLauncher copies the version's Stratus.exe to the stable path. A running
// launcher cannot be overwritten but can be renamed, so the old one moves aside.
func placeLauncher(l Layout, version string) error {
	dst := l.Launcher()
	old := dst + ".old"
	os.Remove(old)
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	b, err := os.ReadFile(filepath.Join(l.VersionDir(version), LauncherName))
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o755)
}

// Install installs or updates from a payload. Nothing running is disturbed
// until the payload is extracted and verified. If the new version fails its
// health check and an older version exists, it switches back automatically.
func Install(zr *zip.Reader, o Options) (Result, error) {
	l := o.Layout
	if err := os.MkdirAll(filepath.Join(l.Root, "versions"), 0o755); err != nil {
		return Result{}, err
	}
	stage := filepath.Join(l.Root, "versions", ".staging-"+randSuffix())
	defer os.RemoveAll(stage)
	files, err := extract(zr, stage)
	if err != nil {
		return Result{}, err
	}
	v := files.Version
	if !release.Valid(v) {
		return Result{}, fmt.Errorf("%w: bad version %q", ErrDamaged, v)
	}
	oldPrevious := l.Previous()
	res := Result{Version: v, Previous: l.Current()}
	if res.Previous == v {
		res.Previous = l.Previous() // reinstalling the same version keeps the rollback target
	}
	o.log("verified Stratus %s (%d files)", v, len(files.Files))

	if n := StopRunning(l.Root, o.StopEverywhere); n > 0 {
		o.log("stopped %d running process(es)", n)
	}
	dir := l.VersionDir(v)
	if err := os.RemoveAll(dir); err != nil {
		return res, fmt.Errorf("remove old copy of %s: %w", v, err)
	}
	if err := os.Rename(stage, dir); err != nil {
		return res, err
	}
	if err := placeLauncher(l, v); err != nil {
		return res, err
	}
	if res.Previous != "" && res.Previous != v {
		if err := l.write("previous", res.Previous); err != nil {
			return res, err
		}
	}
	if err := l.write("current", v); err != nil {
		return res, err
	}
	if err := o.System.Register(l, v, dirSizeKB(dir)); err != nil {
		return res, err
	}
	o.log("starting Stratus %s", v)
	herr := o.start()
	if herr == nil {
		herr = o.health()
	}
	if herr != nil {
		prev := res.Previous
		if prev == "" || prev == v || !(Layout{l.Root}).hasVersion(prev) {
			return res, fmt.Errorf("Stratus %s did not start: %w", v, herr)
		}
		o.log("Stratus %s did not start (%v); switching back to %s", v, herr, prev)
		// The failed version is discarded; the rollback target stays what it was.
		if err := switchTo(o, prev, oldPrevious); err != nil {
			return res, fmt.Errorf("Stratus %s did not start (%v) and switching back to %s failed: %w", v, herr, prev, err)
		}
		os.RemoveAll(dir)
		res.RolledBack = true
		return res, fmt.Errorf("Stratus %s did not start (%v); kept %s", v, herr, prev)
	}
	prune(l, v, res.Previous)
	o.log("Stratus %s is running", v)
	return res, nil
}

func (l Layout) hasVersion(v string) bool {
	_, err := os.Stat(filepath.Join(l.VersionDir(v), "pcs-agent.exe"))
	return err == nil
}

// switchTo makes v active (other becomes the rollback target) and restarts.
func switchTo(o Options, v, other string) error {
	l := o.Layout
	StopRunning(l.Root, false)
	if err := placeLauncher(l, v); err != nil {
		return err
	}
	if err := l.write("current", v); err != nil {
		return err
	}
	if other != "" && other != v {
		l.write("previous", other)
	} else {
		os.Remove(filepath.Join(l.Root, "previous"))
	}
	o.System.Register(l, v, dirSizeKB(l.VersionDir(v)))
	if err := o.start(); err != nil {
		return err
	}
	return o.health()
}

// Rollback switches to the previous version.
func Rollback(o Options) (string, error) {
	l := o.Layout
	cur, prev := l.Current(), l.Previous()
	if prev == "" || prev == cur || !l.hasVersion(prev) {
		return "", errors.New("no previous version to go back to")
	}
	if err := switchTo(o, prev, cur); err != nil {
		return "", err
	}
	return prev, nil
}

// prune keeps the active and previous versions and removes the rest.
func prune(l Layout, keep ...string) {
	ents, _ := os.ReadDir(filepath.Join(l.Root, "versions"))
	for _, e := range ents {
		k := false
		for _, v := range keep {
			k = k || e.Name() == v
		}
		if !k {
			os.RemoveAll(filepath.Join(l.Root, "versions", e.Name()))
		}
	}
	os.Remove(l.Launcher() + ".old")
}

// Uninstall stops Stratus, removes tasks, shortcut, the uninstall entry and the
// program folder. User data and synced folders are kept. The running launcher
// cannot delete itself, so the folder is removed by a detached cleanup after exit.
func Uninstall(o Options) error {
	l := o.Layout
	StopRunning(l.Root, o.StopEverywhere)
	o.System.Unregister()
	ents, _ := os.ReadDir(l.Root)
	self, _ := os.Executable()
	for _, e := range ents {
		p := filepath.Join(l.Root, e.Name())
		if strings.EqualFold(p, self) {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			o.log("could not remove %s: %v", p, err)
		}
	}
	if under(self, l.Root) || strings.EqualFold(filepath.Dir(self), filepath.Clean(l.Root)) {
		return scheduleRemoval(l.Root)
	}
	return os.RemoveAll(l.Root)
}

// UserDataDir is where settings, the login and history live (kept on uninstall).
func UserDataDir() string { return filepath.Dir(agentpath.Home()) }

// SettingsHasCloudFilesRoots reports whether Cloud Files folders are configured;
// their online-only files cannot open while Stratus is not installed.
func SettingsHasCloudFilesRoots() bool {
	b, err := os.ReadFile(filepath.Join(agentpath.Home(), "settings.json"))
	if err != nil {
		return false
	}
	var s struct {
		Roots []json.RawMessage `json:"roots"`
	}
	return json.Unmarshal(b, &s) == nil && len(s.Roots) > 0
}
