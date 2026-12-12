package ondemand

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/rcloneconf"
)

func TestCommandKeepsRCCredentialsOffTheCommandLine(t *testing.T) {
	w := &Worker{Root: Root{Name: "docs", Remote: "pcs:Docs", Local: `C:\pcs\Docs`, Sentinel: ".pcs-root"},
		Bin: "pcs-rclone.exe", Config: `C:\x\rclone.conf`, StateDir: `C:\x\state\docs`, LogDir: `C:\x\logs`,
		PasswordCommand: []string{`C:\a b\pcs-agent.exe`, "credhelper"}}
	cmd := w.Command(context.Background())
	line := strings.Join(cmd.Args, " ")
	for _, want := range []string{"ondemand", "pcs:Docs", `C:\pcs\Docs`, "--root-sentinel .pcs-root",
		"--rc-addr 127.0.0.1:", "--state-dir", "--password-command", "--no-shell"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	user, pass := w.rcCreds()
	if len(pass) < 20 || strings.Contains(line, pass) || strings.Contains(line, "--rc-no-auth") {
		t.Fatalf("rc credentials unsafe: %s", line)
	}
	var sawUser, sawPass bool
	for _, e := range cmd.Env {
		sawUser = sawUser || e == "RCLONE_RC_USER="+user
		sawPass = sawPass || e == "RCLONE_RC_PASS="+pass
	}
	if !sawUser || !sawPass {
		t.Fatal("rc credentials not passed through the environment")
	}
	_, pass2 := w.rcCreds()
	w.Command(context.Background())
	if _, p3 := w.rcCreds(); p3 == pass2 {
		t.Fatal("rc password not rotated per launch")
	}
}

func pcsRclone(t *testing.T) string {
	t.Helper()
	p, _ := filepath.Abs("../../.tools/out/pcs-rclone.exe")
	if _, err := os.Stat(p); err != nil {
		t.Skip("pcs-rclone.exe not built (bash fork/build.sh)")
	}
	return p
}

// TestWorkerRunsAndReportsStatus launches the real engine on a local-folder
// "remote" and talks to it over authenticated loopback rc.
func TestWorkerRunsAndReportsStatus(t *testing.T) {
	bin := pcsRclone(t)
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote")
	os.MkdirAll(remote, 0o755)
	os.WriteFile(filepath.Join(remote, ".pcs-root"), []byte("x"), 0o600)
	for _, n := range []string{"a.txt", "b.txt"} {
		os.WriteFile(filepath.Join(remote, n), []byte(n), 0o600)
	}
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Worker-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Worker-Pass\r\n"), 0o600)

	w := &Worker{Root: Root{Name: "fx", Remote: "fx:", Local: filepath.Join(dir, "root"), Sentinel: ".pcs-root"},
		Bin: bin, Config: conf, StateDir: filepath.Join(dir, "state"), LogDir: dir,
		PasswordCommand: []string{helper}}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		cmd.Wait()
		w.Unregister(context.Background())
	}()

	deadline := time.Now().Add(30 * time.Second)
	var st Status
	for {
		var err error
		st, err = w.Status(context.Background())
		if err == nil && st.TrackedFiles == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine not healthy: %v %+v", err, st)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err := w.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.Local, ".pcs-root")); err == nil {
		t.Fatal("sentinel projected locally")
	}
	// Wrong credentials are rejected by the engine's rc server.
	w.mu.Lock()
	w.rcPass = "wrong"
	w.mu.Unlock()
	if _, err := w.Status(context.Background()); err == nil {
		t.Fatal("rc accepted a wrong password")
	}
}
