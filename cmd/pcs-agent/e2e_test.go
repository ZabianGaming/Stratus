package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/rcloneconf"
)

var agentExe string

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", "pcs-e2e-bin")
	agentExe = filepath.Join(dir, "pcs-agent.exe")
	if out, err := exec.Command("go", "build", "-o", agentExe, ".").CombinedOutput(); err != nil {
		os.Stderr.Write(out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	t    *testing.T
	home string
}

func newEnv(t *testing.T) *env {
	return &env{t: t, home: filepath.Join(t.TempDir(), "home dir")}
}

func (e *env) cmd(args ...string) *exec.Cmd {
	c := exec.Command(agentExe, args...)
	c.Env = append(os.Environ(), "PCS_HOME="+e.home)
	return c
}

func (e *env) run(args ...string) (string, error) {
	var out bytes.Buffer
	c := e.cmd(args...)
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.String(), err
}

type status struct {
	PID  int    `json:"pid"`
	Auth string `json:"auth"`
}

func (e *env) status() (status, error) {
	out, err := e.run("status")
	var s status
	if err == nil {
		err = json.Unmarshal([]byte(out), &s)
	}
	return s, err
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("timed out after %v waiting for %s", d, what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestCredhelperRequiresInitAndRefusesPasswordChange(t *testing.T) {
	e := newEnv(t)
	if out, err := e.cmd("credhelper").Output(); err == nil || len(out) != 0 {
		t.Fatalf("credhelper before init: err=%v stdout=%q", err, out)
	}
	if out, err := e.run("creds", "init"); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	out, err := e.run("credhelper")
	if err != nil || len(strings.TrimSpace(out)) != 43 {
		t.Fatalf("credhelper: err=%v len=%d", err, len(strings.TrimSpace(out)))
	}
	c := e.cmd("credhelper")
	c.Env = append(c.Env, "RCLONE_PASSWORD_CHANGE=1")
	if b, err := c.Output(); err == nil || len(b) != 0 {
		t.Fatal("credhelper allowed rclone to change the config password")
	}
}

func TestImportedConfigIsUsableByRclone(t *testing.T) {
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if _, err := os.Stat(rcl); err != nil {
		t.Skip("rclone not available")
	}
	e := newEnv(t)
	e.run("creds", "init")
	src := filepath.Join(t.TempDir(), "plain.conf")
	os.WriteFile(src, []byte("[fx]\ntype = alias\nremote = C:\\x\n"), 0o600)
	if out, err := e.run("creds", "import", src); err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	if out, err := e.run("creds", "verify"); err != nil {
		t.Fatalf("verify: %v %s", err, out)
	}
	c := exec.Command(rcl, "listremotes", "--config", filepath.Join(e.home, "creds", "rclone.conf"),
		"--ask-password=false", "--password-command", `"`+agentExe+`" credhelper`)
	c.Env = append(os.Environ(), "PCS_HOME="+e.home)
	out, err := c.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "fx:" {
		t.Fatalf("rclone could not use the agent's config: %v %s", err, out)
	}
}

func TestKeeperRestartsCoreAndLeavesNoOrphans(t *testing.T) {
	e := newEnv(t)
	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer keeper.Process.Kill()

	var s status
	waitFor(t, 15*time.Second, "agent status", func() bool {
		var err error
		s, err = e.status()
		return err == nil && s.PID != 0
	})
	if s.Auth != "unconfigured" {
		t.Fatalf("auth state with no credentials = %q", s.Auth)
	}

	// A second keeper must refuse to start (no duplicate agents).
	if out, err := e.run("run"); err == nil || !strings.Contains(out, "already running") {
		t.Fatalf("second keeper: err=%v out=%q", err, out)
	}

	// Kill the core: the keeper must bring it back within 15 s.
	first := s.PID
	p, _ := os.FindProcess(first)
	p.Kill()
	start := time.Now()
	waitFor(t, 15*time.Second, "core restart", func() bool {
		ns, err := e.status()
		if err == nil && ns.PID != 0 && ns.PID != first {
			s = ns
			return true
		}
		return false
	})
	t.Logf("core recovered in %v", time.Since(start).Round(10*time.Millisecond))

	// Kill the keeper: its job object must take the core down with it.
	keeper.Process.Kill()
	keeper.Wait()
	waitFor(t, 5*time.Second, "core exit after keeper death", func() bool { return !alive(s.PID) })
}

// TestLiveAgentConnectsToSandbox imports the sandbox remote into a throwaway
// agent home, runs the agent, and expects the probe (one shallow, read-only
// listing of the sandbox root) to report "connected". It then scans the home
// for the token and config password (R14) and logs out.
func TestLiveAgentConnectsToSandbox(t *testing.T) {
	if os.Getenv("PCS_LIVE") != "1" {
		t.Skip("set PCS_LIVE=1 to run against the pCloud sandbox")
	}
	src := filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "sandbox", "rclone.conf")
	plain, err := os.ReadFile(src)
	if err != nil {
		t.Skip("sandbox config not present")
	}
	secs, err := rcloneconf.Parse(plain)
	if err != nil || secs["pcs-sandbox"]["root_folder_id"] == "" || secs["pcs-sandbox"]["root_folder_id"] == "0" {
		t.Fatal("sandbox remote not scoped by root_folder_id; refusing")
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.Unmarshal([]byte(secs["pcs-sandbox"]["token"]), &tok)
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")

	e := newEnv(t)
	e.run("creds", "init")
	if out, err := e.run("creds", "import", src); err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	set, _ := json.Marshal(map[string]string{"remote": "pcs-sandbox", "rclone": rcl})
	os.WriteFile(filepath.Join(e.home, "settings.json"), set, 0o600)
	defer e.run("creds", "logout", "--yes")

	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	var s status
	waitFor(t, 90*time.Second, "auth connected", func() bool {
		s, _ = e.status()
		return s.Auth == "connected"
	})
	keeper.Process.Kill()
	keeper.Wait()
	waitFor(t, 5*time.Second, "core exit", func() bool { return !alive(s.PID) })

	pw, _ := e.cmd("credhelper").Output()
	needles := []string{tok.AccessToken, strings.TrimSpace(string(pw))}
	filepath.Walk(e.home, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		for _, n := range needles {
			if len(n) > 8 && bytes.Contains(b, []byte(n)) {
				t.Errorf("secret found in %s", p)
			}
		}
		return nil
	})
}
