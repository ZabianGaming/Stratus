package install

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// payload builds a release payload; corrupt makes one file not match files.json.
func payload(t *testing.T, version string, corrupt bool, extra ...string) *zip.Reader {
	t.Helper()
	contents := map[string]string{
		"Stratus.exe": "launcher " + version, "pcs-agent.exe": "agent " + version,
		"pcs-tray.exe": "tray " + version, "rclone.exe": "rclone",
	}
	files := Files{Version: version, Files: map[string]string{}}
	for n, c := range contents {
		sum := sha256.Sum256([]byte(c))
		files.Files[n] = hex.EncodeToString(sum[:])
	}
	if corrupt {
		contents["pcs-agent.exe"] = "tampered"
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range contents {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	for _, n := range extra {
		w, _ := zw.Create(n)
		w.Write([]byte("x"))
	}
	fj, _ := json.Marshal(files)
	w, _ := zw.Create(FilesName)
	w.Write(fj)
	zw.Close()
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

type rig struct {
	o       Options
	starts  int
	healthy func(version string) bool
}

func newRig(t *testing.T) *rig {
	r := &rig{healthy: func(string) bool { return true }}
	l := Layout{Root: filepath.Join(t.TempDir(), "Stratus")}
	r.o = Options{Layout: l, System: System{Fake: true},
		Start: func() error { r.starts++; return nil },
		Health: func(context.Context) error {
			if !r.healthy(l.Current()) {
				return errors.New("agent kept restarting")
			}
			return nil
		}}
	return r
}

func read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFreshInstallPlacesVerifiedVersionAndLauncher(t *testing.T) {
	r := newRig(t)
	res, err := Install(payload(t, "1.0.0", false), r.o)
	if err != nil || res.Version != "1.0.0" || res.Previous != "" {
		t.Fatalf("install: %+v %v", res, err)
	}
	l := r.o.Layout
	if l.Current() != "1.0.0" || !l.Installed() || r.starts != 1 {
		t.Fatalf("current %q installed %v starts %d", l.Current(), l.Installed(), r.starts)
	}
	if read(t, l.Launcher()) != "launcher 1.0.0" {
		t.Fatal("launcher not placed at the stable path")
	}
	agent, _, _ := l.Binaries()
	if err := VerifyRunning(agent); err != nil {
		t.Fatalf("installed files do not verify: %v", err)
	}
	os.WriteFile(agent, []byte("modified"), 0o755)
	if err := VerifyRunning(agent); !errors.Is(err, ErrDamaged) {
		t.Fatalf("modified binary not detected: %v", err)
	}
}

func TestDamagedPayloadChangesNothing(t *testing.T) {
	r := newRig(t)
	Install(payload(t, "1.0.0", false), r.o)
	if _, err := Install(payload(t, "1.1.0", true), r.o); !errors.Is(err, ErrDamaged) {
		t.Fatalf("tampered payload: %v", err)
	}
	if _, err := Install(payload(t, "1.2.0", false, "..evil"), r.o); err == nil {
		t.Fatal("payload with an unexpected entry accepted")
	}
	l := r.o.Layout
	if l.Current() != "1.0.0" || r.starts != 1 {
		t.Fatalf("running install disturbed: current %q starts %d", l.Current(), r.starts)
	}
	ents, _ := os.ReadDir(filepath.Join(l.Root, "versions"))
	if len(ents) != 1 {
		t.Fatalf("leftovers in versions: %d entries", len(ents))
	}
}

func TestUpdateKeepsPreviousAndPrunesOlder(t *testing.T) {
	r := newRig(t)
	for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
		if _, err := Install(payload(t, v, false), r.o); err != nil {
			t.Fatal(err)
		}
	}
	l := r.o.Layout
	if l.Current() != "1.2.0" || l.Previous() != "1.1.0" {
		t.Fatalf("current %q previous %q", l.Current(), l.Previous())
	}
	ents, _ := os.ReadDir(filepath.Join(l.Root, "versions"))
	if len(ents) != 2 {
		t.Fatalf("want current + previous only, got %d", len(ents))
	}
	if v, err := Rollback(r.o); err != nil || v != "1.1.0" || l.Current() != "1.1.0" || l.Previous() != "1.2.0" {
		t.Fatalf("rollback: %q %v (current %q previous %q)", v, err, l.Current(), l.Previous())
	}
	if read(t, l.Launcher()) != "launcher 1.1.0" {
		t.Fatal("rollback did not restore the launcher")
	}
}

func TestFailedUpdateSwitchesBack(t *testing.T) {
	r := newRig(t)
	Install(payload(t, "1.0.0", false), r.o)
	r.healthy = func(v string) bool { return v != "2.0.0" }
	res, err := Install(payload(t, "2.0.0", false), r.o)
	if err == nil || !res.RolledBack || !strings.Contains(err.Error(), "kept 1.0.0") {
		t.Fatalf("failed update: %+v %v", res, err)
	}
	l := r.o.Layout
	if l.Current() != "1.0.0" || read(t, l.Launcher()) != "launcher 1.0.0" {
		t.Fatalf("not switched back: current %q", l.Current())
	}
	if r.starts != 3 { // first install, failed update, restart of the old version
		t.Fatalf("starts %d", r.starts)
	}
	if l.Previous() == "2.0.0" || l.hasVersion("2.0.0") {
		t.Fatalf("failed version kept as rollback target: previous %q", l.Previous())
	}
}

func TestFailedFreshInstallReportsError(t *testing.T) {
	r := newRig(t)
	r.healthy = func(string) bool { return false }
	if _, err := Install(payload(t, "1.0.0", false), r.o); err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("got %v", err)
	}
}

func TestUninstallRemovesProgramFilesOnly(t *testing.T) {
	r := newRig(t)
	data := filepath.Join(t.TempDir(), "PcloudSync")
	os.MkdirAll(data, 0o700)
	os.WriteFile(filepath.Join(data, "settings.json"), []byte("{}"), 0o600)
	Install(payload(t, "1.0.0", false), r.o)
	if err := Uninstall(r.o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r.o.Layout.Root); !os.IsNotExist(err) {
		t.Fatalf("program folder still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "settings.json")); err != nil {
		t.Fatal("user data removed")
	}
}

func TestStopRunningMatchesOnlyStratusProcesses(t *testing.T) {
	root := `C:\Users\u\AppData\Local\Programs\Stratus`
	dev := t.TempDir()
	os.WriteFile(filepath.Join(dev, "pcs-agent.exe"), nil, 0o755)
	for _, c := range []struct {
		image      string
		everywhere bool
		want       bool
	}{
		{root + `\versions\1.0.0\rclone.exe`, false, true},
		{`C:\Tools\rclone\rclone.exe`, true, false}, // the owner's own rclone
		{filepath.Join(dev, "rclone.exe"), true, true},
		{filepath.Join(dev, "rclone.exe"), false, false},
		{`D:\x\pcs-tray.exe`, true, true},
		{`C:\Windows\explorer.exe`, true, false},
		{root + `X\pcs-agent.exe`, false, false}, // sibling folder with a common prefix
	} {
		if got := isOurs(proc{image: c.image}, root, c.everywhere); got != c.want {
			t.Errorf("isOurs(%s, everywhere=%v) = %v", c.image, c.everywhere, got)
		}
	}
}

func TestHasOlderThan(t *testing.T) {
	for _, c := range []struct {
		cur, prev string
		want      bool
	}{{"", "", false}, {"0.3.1", "", false}, {"0.3.1", "0.3.0", true}, {"0.3.0", "", true}, {"0.4.0", "0.3.1", false}} {
		l := Layout{Root: t.TempDir()}
		if c.cur != "" {
			l.write("current", c.cur)
		}
		if c.prev != "" {
			l.write("previous", c.prev)
		}
		if got := l.HasOlderThan("0.3.1"); got != c.want {
			t.Errorf("current %q previous %q: %v", c.cur, c.prev, got)
		}
	}
}
