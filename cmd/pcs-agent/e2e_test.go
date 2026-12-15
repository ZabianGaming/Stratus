package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/cfroot"
	"pcloudsync/internal/drive"
	"pcloudsync/internal/pcloudapi/pcloudfake"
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

	// The core runs below normal so games and foreground programs come first.
	if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(s.PID)); err == nil {
		class, _ := windows.GetPriorityClass(h)
		windows.CloseHandle(h)
		if class != windows.BELOW_NORMAL_PRIORITY_CLASS {
			t.Fatalf("core priority class %#x, want below normal", class)
		}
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

type e2eRoot struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	PID     int    `json:"pid"`
	Letter  string `json:"letter"`
	Error   string `json:"error"`
	Tracked int    `json:"tracked_files"`
	Blocked *struct {
		Local, Remote int
	} `json:"deletes_blocked"`
}

func (e *env) roots() []e2eRoot {
	out, err := e.run("status")
	if err != nil {
		return nil
	}
	var s struct {
		Roots []e2eRoot `json:"roots"`
	}
	json.Unmarshal([]byte(out), &s)
	return s.Roots
}

func freeDriveLetter() string {
	for c := 'Y'; c >= 'H'; c-- {
		if _, err := os.Stat(string(c) + `:\`); err != nil {
			if _, err := drive.Target(string(c)); errors.Is(err, drive.ErrNotMapped) {
				return string(c)
			}
		}
	}
	return ""
}

// TestAgentRunsOndemandRoot: the core supervises a real pcs-rclone engine on a
// local-folder remote, maps its drive letter, restarts the engine when killed,
// forwards deletion approvals, and leaves no engine behind when the keeper dies.
func TestAgentRunsOndemandRoot(t *testing.T) {
	engineBin, _ := filepath.Abs("../../.tools/out/pcs-rclone.exe")
	if _, err := os.Stat(engineBin); err != nil {
		t.Skip("pcs-rclone.exe not built (bash fork/build.sh)")
	}
	e := newEnv(t)
	e.run("creds", "init")
	remote := filepath.Join(t.TempDir(), "remote")
	os.MkdirAll(remote, 0o755)
	os.WriteFile(filepath.Join(remote, ".pcs-root"), []byte("fixture"), 0o600)
	for i := 0; i < 30; i++ {
		os.WriteFile(filepath.Join(remote, fmt.Sprintf("f%02d.txt", i)), []byte(fmt.Sprint(i)), 0o600)
	}
	src := filepath.Join(t.TempDir(), "plain.conf")
	os.WriteFile(src, []byte("[pcs]\ntype = alias\nremote = "+remote+"\n"), 0o600)
	if out, err := e.run("creds", "import", src); err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	local := filepath.Join(t.TempDir(), "Cloud")
	letter := freeDriveLetter()
	os.MkdirAll(filepath.Join(remote, "Keep"), 0o755)
	os.WriteFile(filepath.Join(remote, "Keep", "k.bin"), make([]byte, 32<<10), 0o600)
	set, _ := json.Marshal(map[string]any{"remote": "pcs", "engine": engineBin,
		"roots": []map[string]any{{"name": "main", "remote": "pcs:", "local": local, "letter": letter,
			"policies": []map[string]string{{"path": "Keep", "policy": "keep"}}}}})
	os.WriteFile(filepath.Join(e.home, "settings.json"), set, 0o600)

	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		keeper.Process.Kill()
		keeper.Wait()
		exec.Command(engineBin, "ondemand", "unregister", "--force", "--state-dir",
			filepath.Join(e.home, "engines", "main"), local).Run()
		if letter != "" {
			drive.Remove(letter, local)
		}
	}()

	var r e2eRoot
	waitFor(t, 60*time.Second, "root running with 30 files", func() bool {
		rs := e.roots()
		if len(rs) == 1 {
			r = rs[0]
		}
		return r.State == "running" && r.Tracked == 31
	})
	waitFor(t, 30*time.Second, "keep policy satisfied", func() bool {
		out, err := e.run("policy-report", "main")
		return err == nil && strings.Contains(out, `"satisfied":true`) && strings.Contains(out, `"dehydrated":0`)
	})
	info, err := cfroot.Lookup(local)
	if err != nil || !info.IsOurs() {
		t.Fatalf("root not registered as an rclone ondemand root: %+v %v", info, err)
	}
	if letter != "" {
		if _, err := os.Stat(letter + `:\f00.txt`); err != nil {
			t.Fatalf("drive letter %s: does not show the root: %v", letter, err)
		}
	}

	// Kill the engine: the core's supervisor restarts it.
	first := r.PID
	p, _ := os.FindProcess(first)
	p.Kill()
	waitFor(t, 20*time.Second, "engine restart", func() bool {
		rs := e.roots()
		return len(rs) == 1 && rs[0].State == "running" && rs[0].PID != 0 && rs[0].PID != first && rs[0].Tracked == 31
	})

	// Mass local delete is held; approval through the agent applies it.
	for i := 0; i < 20; i++ {
		os.Remove(filepath.Join(local, fmt.Sprintf("f%02d.txt", i)))
	}
	waitFor(t, 60*time.Second, "deletes held", func() bool {
		rs := e.roots()
		return len(rs) == 1 && rs[0].Blocked != nil && rs[0].Blocked.Remote == 20
	})
	if n, _ := os.ReadDir(remote); len(n) != 32 {
		t.Fatalf("remote changed while deletes were held: %d entries", len(n))
	}
	if out, err := e.run("approve-deletes", "main", "0", "20"); err != nil {
		t.Fatalf("approve: %v %s", err, out)
	}
	waitFor(t, 60*time.Second, "approved deletes applied", func() bool {
		n, _ := os.ReadDir(remote)
		return len(n) == 12
	})

	// Keeper death takes the core and the engine down (job objects).
	enginePID := e.roots()[0].PID
	keeper.Process.Kill()
	keeper.Wait()
	waitFor(t, 10*time.Second, "engine exit after keeper death", func() bool { return !alive(enginePID) })
}

type e2ePair struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	Outcome string `json:"last_outcome"`
	Preview *struct {
		Same, Differ, OnlyLocal, OnlyRemote int
	} `json:"preview"`
}

func (e *env) pairs() []e2ePair {
	out, err := e.run("status")
	if err != nil {
		return nil
	}
	var s struct {
		Pairs []e2ePair `json:"pairs"`
	}
	json.Unmarshal([]byte(out), &s)
	return s.Pairs
}

// TestAgentRunsFolderPair: a two-way pair waits for an explicit preview and
// init, then syncs on local changes (watcher) and on schedule, holding the
// account lease on a fake pCloud API for every run.
func TestAgentRunsFolderPair(t *testing.T) {
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if _, err := os.Stat(rcl); err != nil {
		t.Skip("rclone not available")
	}
	fake, srv := pcloudfake.New()
	defer srv.Close()
	e := newEnv(t)
	e.run("creds", "init")
	cloud := filepath.Join(t.TempDir(), "cloud")
	os.MkdirAll(cloud, 0o755)
	os.WriteFile(filepath.Join(cloud, "cloud.txt"), []byte("c"), 0o600)
	src := filepath.Join(t.TempDir(), "plain.conf")
	// The pcloud-type section supplies the lease API token; the alias is the pair target.
	os.WriteFile(src, []byte("[pcs]\ntype = pcloud\nhostname = api.pcloud.com\ntoken = {\"access_token\":\"good\"}\n\n[fx]\ntype = alias\nremote = "+cloud+"\n"), 0o600)
	if out, err := e.run("creds", "import", src); err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	local := filepath.Join(t.TempDir(), "Docs")
	os.MkdirAll(local, 0o755)
	os.WriteFile(filepath.Join(local, "local.txt"), []byte("l"), 0o600)
	set, _ := json.Marshal(map[string]any{"remote": "fx", "lease_remote": "pcs", "rclone": rcl, "engine": "none",
		"lease_root_id": 0, "lease_api_url": srv.URL,
		"pairs": []map[string]any{{"name": "docs", "local": local, "remote": "fx:", "mode": "two-way", "interval": int64(time.Hour)}}})
	os.WriteFile(filepath.Join(e.home, "settings.json"), set, 0o600)
	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { keeper.Process.Kill(); keeper.Wait() }()

	// Nothing differs between the sides, so the first sync starts by itself
	// after its preview (ADR-0015); a first sync with anything to decide waits
	// (internal/pairs TestFirstSyncWaitsForReviewWhenFilesDiffer).
	waitFor(t, 60*time.Second, "automatic first sync merged", func() bool {
		_, e1 := os.Stat(filepath.Join(cloud, "local.txt"))
		_, e2 := os.Stat(filepath.Join(local, "cloud.txt"))
		return e1 == nil && e2 == nil
	})
	waitFor(t, 30*time.Second, "pair idle with its first-sync preview", func() bool {
		ps := e.pairs()
		return len(ps) == 1 && ps[0].State == "idle" && ps[0].Preview != nil && ps[0].Preview.OnlyLocal == 1 && ps[0].Preview.OnlyRemote == 1
	})
	// A local change is picked up by the watcher (the interval is an hour).
	os.WriteFile(filepath.Join(local, "later.txt"), []byte("w"), 0o600)
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(cloud, "later.txt")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			st, _ := e.run("status")
			log, _ := os.ReadFile(filepath.Join(e.home, "logs", "pair-docs.log"))
			t.Fatalf("watcher-triggered run did not happen; status: %s; log tail: %s", st, tail(string(log), 1500))
		}
		time.Sleep(200 * time.Millisecond)
	}
	if fake.Count("createfolder") < 2 {
		t.Fatalf("runs did not take the lease (createfolder calls: %d)", fake.Count("createfolder"))
	}
	waitFor(t, 30*time.Second, "leases released after each run", func() bool {
		id, ok := fake.Find("leases")
		return ok && len(fake.Children(id)) == 0 && fake.Count("deletefolderrecursive") >= 2
	})
}

// TestAgentRunsSeveralMirrors: two full mirrors of sibling pCloud folders
// sync side by side; a third of their parent is refused, before and after
// saving (ADR-0018).
func TestAgentRunsSeveralMirrors(t *testing.T) {
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if _, err := os.Stat(rcl); err != nil {
		t.Skip("rclone not available")
	}
	_, srv := pcloudfake.New()
	defer srv.Close()
	e := newEnv(t)
	e.run("creds", "init")
	cloud := filepath.Join(t.TempDir(), "cloud")
	for _, who := range []string{"Drew", "Wife"} {
		os.MkdirAll(filepath.Join(cloud, who), 0o755)
		os.WriteFile(filepath.Join(cloud, who, who+"-cloud.txt"), []byte(who), 0o600)
	}
	src := filepath.Join(t.TempDir(), "plain.conf")
	os.WriteFile(src, []byte("[pcs]\ntype = pcloud\nhostname = api.pcloud.com\ntoken = {\"access_token\":\"good\"}\n\n[fx]\ntype = alias\nremote = "+cloud+"\n"), 0o600)
	if out, err := e.run("creds", "import", src); err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	locals := map[string]string{}
	var ps []map[string]any
	for _, who := range []string{"Drew", "Wife"} {
		l := filepath.Join(t.TempDir(), who)
		os.MkdirAll(l, 0o755)
		os.WriteFile(filepath.Join(l, who+"-local.txt"), []byte(who), 0o600)
		locals[who] = l
		name := "mirror-" + strings.ToLower(who)
		if who == "Drew" {
			name = "mirror" // the name older versions gave their one mirror
		}
		ps = append(ps, map[string]any{"name": name, "local": l, "remote": "fx:" + who, "mode": "two-way", "interval": int64(time.Hour)})
	}
	settings := map[string]any{"remote": "fx", "lease_remote": "pcs", "rclone": rcl, "engine": "none",
		"lease_root_id": 0, "lease_api_url": srv.URL, "pairs": ps}
	set, _ := json.Marshal(settings)
	os.WriteFile(filepath.Join(e.home, "settings.json"), set, 0o600)
	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { keeper.Process.Kill(); keeper.Wait() }()

	waitFor(t, 90*time.Second, "both mirrors merged", func() bool {
		for who, l := range locals {
			if _, err := os.Stat(filepath.Join(cloud, who, who+"-local.txt")); err != nil {
				return false
			}
			if _, err := os.Stat(filepath.Join(l, who+"-cloud.txt")); err != nil {
				return false
			}
		}
		return true
	})
	// Nothing crossed between the two mirrors.
	if _, err := os.Stat(filepath.Join(locals["Drew"], "Wife-cloud.txt")); err == nil {
		t.Fatal("a file of one mirror reached the other")
	}
	// A mirror of their parent (the whole fixture) is refused by the check the
	// wizard runs before saving.
	parent := filepath.Join(t.TempDir(), "All")
	os.MkdirAll(parent, 0o755)
	settings["pairs"] = append(ps, map[string]any{"name": "mirror-all", "local": parent, "remote": "fx:", "mode": "two-way"})
	chk, err := e.call("settings-check", settings)
	if err != nil {
		t.Fatal(err)
	}
	errs, _ := chk["pairs"].(map[string]any)
	if chk["ok"] == true || !strings.Contains(fmt.Sprint(errs["mirror-all"]), "same files would sync twice") {
		t.Fatalf("parent mirror not refused: %v", chk)
	}
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

func (e *env) call(method string, params any) (map[string]any, error) {
	b, _ := json.Marshal(params)
	args := []string{"call", method}
	if params != nil {
		args = append(args, string(b))
	}
	out, err := e.run(args...)
	if err != nil {
		return nil, fmt.Errorf("%v: %s", err, out)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		var arr []any
		if json.Unmarshal([]byte(out), &arr) == nil {
			return map[string]any{"items": arr}, nil
		}
		return nil, fmt.Errorf("bad json %q", out)
	}
	return m, nil
}

// TestDashboardAPI covers the IPC calls the dashboard uses: health summary,
// conflicts, diagnostics, inventory, settings check/save (save restarts the
// core with the new settings, without tripping the breaker).
func TestDashboardAPI(t *testing.T) {
	e := newEnv(t)
	e.run("creds", "init")
	pairDir := filepath.Join(t.TempDir(), "Docs")
	os.MkdirAll(pairDir, 0o755)
	os.WriteFile(filepath.Join(pairDir, "x.txt"), []byte("mine"), 0o600)
	os.WriteFile(filepath.Join(pairDir, "x (conflict 20261212-020804).txt"), []byte("theirs"), 0o600)
	set, _ := json.Marshal(map[string]any{"remote": "pcs", "engine": "none",
		"pairs": []map[string]any{{"name": "docs", "local": pairDir, "remote": "pcs:Docs", "mode": "two-way", "single_writer": true}}})
	os.WriteFile(filepath.Join(e.home, "settings.json"), set, 0o600)
	keeper := e.cmd("run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { keeper.Process.Kill(); keeper.Wait() }()
	waitFor(t, 20*time.Second, "agent up", func() bool { s, err := e.status(); return err == nil && s.PID != 0 })

	st, err := e.call("status", nil)
	if err != nil {
		t.Fatal(err)
	}
	sum, _ := st["summary"].(map[string]any)
	if sum["state"] != "unconfigured" {
		t.Fatalf("summary with no login: %v", st["summary"])
	}

	c, err := e.call("conflicts", nil)
	if err != nil {
		t.Fatal(err)
	}
	if items, _ := c["items"].([]any); len(items) != 1 {
		t.Fatalf("conflicts: %v", c)
	}
	if _, err := e.call("conflict-resolve", map[string]string{"path": filepath.Join(pairDir, "x.txt"), "action": "discard"}); err == nil {
		t.Fatal("resolved a non-conflict file")
	}

	if _, err := e.call("logout", map[string]bool{"confirm": false}); err == nil {
		t.Fatal("unconfirmed logout accepted")
	}
	if _, err := os.Stat(filepath.Join(e.home, "creds", "config.key")); err != nil {
		t.Fatal("credentials touched by a refused logout")
	}

	d, err := e.call("diagnostics", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := d["path"].(string); p == "" {
		t.Fatalf("diagnostics: %v", d)
	} else if _, err := os.Stat(p); err != nil {
		t.Fatalf("diagnostics zip missing: %v", err)
	}

	inv, err := e.call("inventory", nil)
	if err != nil {
		t.Fatal(err)
	}
	if drives, _ := inv["drives"].([]any); len(drives) == 0 {
		t.Fatalf("inventory: %v", inv)
	}

	bad := map[string]any{"remote": "pcs", "pairs": []map[string]any{{"name": "bad", "local": "relative", "remote": "pcs:B", "mode": "two-way"}}}
	chk, err := e.call("settings-check", bad)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := chk["ok"].(bool); ok {
		t.Fatalf("invalid settings accepted: %v", chk)
	}
	if _, err := e.call("settings-save", bad); err == nil {
		t.Fatal("invalid settings saved")
	}

	before, _ := e.status()
	good := map[string]any{"remote": "pcs", "engine": "none",
		"pairs": []map[string]any{{"name": "renamed", "local": pairDir, "remote": "pcs:Docs", "mode": "two-way", "single_writer": true}}}
	if _, err := e.call("settings-save", good); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 20*time.Second, "core restarted with new settings", func() bool {
		s, err := e.status()
		ps := e.pairs()
		return err == nil && s.PID != before.PID && len(ps) == 1 && ps[0].Name == "renamed"
	})
	if _, err := os.Stat(filepath.Join(e.home, "settings.json.bak")); err != nil {
		t.Fatal("previous settings not kept")
	}
}

// Quit Stratus (tray): the core stops, and the keeper exits 0 instead of
// restarting it, so Task Scheduler does not bring it back (ADR-0015).
func TestQuitStopsKeeperAndCore(t *testing.T) {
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
	if out, err := e.run("call", "quit"); err != nil {
		t.Fatalf("quit: %v %s", err, out)
	}
	exited := make(chan error, 1)
	go func() { exited <- keeper.Wait() }()
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("keeper exit: %v (Task Scheduler would restart it)", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("keeper kept running after quit")
	}
	waitFor(t, 5*time.Second, "core exit", func() bool { return !alive(s.PID) })
}
