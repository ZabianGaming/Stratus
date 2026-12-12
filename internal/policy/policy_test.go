package policy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/ondemand"
	. "pcloudsync/internal/policy"
	"pcloudsync/internal/rcloneconf"
)

func TestValidate(t *testing.T) {
	bad := [][]Rule{
		{{Path: "", Policy: Keep}},
		{{Path: `..\x`, Policy: Keep}},
		{{Path: `C:\abs`, Policy: Keep}},
		{{Path: "a", Policy: "sometimes"}},
		{{Path: "a", Policy: Keep}, {Path: "A", Policy: OnlineOnly}},
	}
	for _, rs := range bad {
		if err := Validate(rs); err == nil {
			t.Errorf("accepted %+v", rs)
		}
	}
	if err := Validate([]Rule{{Path: "Photos", Policy: Keep}, {Path: "Photos/Raw", Policy: OnlineOnly}}); err != nil {
		t.Fatal(err)
	}
}

func TestExcludeArgs(t *testing.T) {
	got := strings.Join(ExcludeArgs([]Rule{{Path: "Temp Stuff", Policy: Exclude}, {Path: "Photos", Policy: Keep}}), " ")
	if got != "--exclude /Temp Stuff/**" {
		t.Fatalf("got %q", got)
	}
}

func pcsRclone(t *testing.T) string {
	t.Helper()
	p, _ := filepath.Abs("../../.tools/out/pcs-rclone.exe")
	if _, err := os.Stat(p); err != nil {
		t.Skip("pcs-rclone.exe not built")
	}
	return p
}

// fixture starts a real engine over folders keep/, cold/ and normal/.
func fixture(t *testing.T) *ondemand.Worker {
	t.Helper()
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote")
	for _, d := range []string{"keep/sub", "cold", "normal"} {
		os.MkdirAll(filepath.Join(remote, d), 0o755)
	}
	os.WriteFile(filepath.Join(remote, ".pcs-root"), []byte("x"), 0o600)
	for _, f := range []string{"keep/a.bin", "keep/sub/b.bin", "cold/c.bin", "cold/d.bin", "normal/e.bin"} {
		os.WriteFile(filepath.Join(remote, f), make([]byte, 64<<10), 0o600)
	}
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Policy-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Policy-Pass\r\n"), 0o600)
	w := &ondemand.Worker{Root: ondemand.Root{Name: "pol", Remote: "fx:", Local: filepath.Join(dir, "root")},
		Bin: pcsRclone(t), Config: conf, StateDir: filepath.Join(dir, "state"), LogDir: dir, PasswordCommand: []string{helper}}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); cmd.Wait(); w.Unregister(context.Background()) })
	waitUntil(t, 30*time.Second, "engine ready", func() bool {
		st, err := w.Status(context.Background())
		return err == nil && st.TrackedFiles == 5
	})
	return w
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func TestApplyReachesDesiredState(t *testing.T) {
	w := fixture(t)
	for _, f := range []string{"cold/c.bin", "cold/d.bin"} { // user opened these earlier
		os.ReadFile(filepath.Join(w.Local, f))
	}
	rules := []Rule{{Path: "keep", Policy: Keep}, {Path: "cold", Policy: OnlineOnly}, {Path: "normal", Policy: OnDemand}}
	before, err := Report(w.Local, rules)
	if err != nil {
		t.Fatal(err)
	}
	if before[0].Satisfied || before[1].Satisfied {
		t.Fatalf("fixture already satisfied: %+v", before)
	}
	if err := Apply(context.Background(), w.Local, rules, func() uint64 { return 1 << 40 }); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 60*time.Second, "policies satisfied", func() bool {
		rep, err := Report(w.Local, rules)
		return err == nil && rep[0].Satisfied && rep[1].Satisfied && rep[2].Satisfied
	})
	rep, _ := Report(w.Local, rules)
	if rep[0].Files != 2 || rep[0].Dehydrated != 0 || rep[1].Hydrated != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
}

func TestApplyRefusesKeepWithoutSpace(t *testing.T) {
	w := fixture(t)
	err := Apply(context.Background(), w.Local, []Rule{{Path: "keep", Policy: Keep}}, func() uint64 { return 1000 })
	if !errors.Is(err, ErrInsufficientSpace) {
		t.Fatalf("got %v", err)
	}
	rep, _ := Report(w.Local, []Rule{{Path: "keep", Policy: Keep}})
	if rep[0].Pinned {
		t.Fatal("folder pinned despite insufficient space")
	}
}
