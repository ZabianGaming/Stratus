package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDashboardCallsAreAllowListed(t *testing.T) {
	for _, m := range []string{"creds", "credhelper", "task", "approve-deletes-all", "call", ""} {
		if _, err := agentCall(m, nil); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("method %q not refused: %v", m, err)
		}
	}
}

func TestOpenRefusesPathsOutsideSyncedFolders(t *testing.T) {
	for _, p := range []string{os.Getenv("SystemRoot"), filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), `C:\`} {
		if err := openInExplorer(p); err == nil {
			t.Errorf("opened %s", p)
		}
	}
	for _, u := range []string{"https://evil.example/", "file:///C:/Windows", "http://my.pcloud.com/"} {
		if err := openWeb(u); err == nil {
			t.Errorf("opened %s", u)
		}
	}
}

// TestClosingUILeavesAgentRunning: the Phase 4 acceptance criterion. The tray
// and the dashboard are killed; the agent (same PID) keeps answering.
func TestClosingUILeavesAgentRunning(t *testing.T) {
	// Not t.TempDir: the dashboard's WebView2 helper processes outlive the
	// killed window for a moment and keep files open in its data folder.
	dir, err := os.MkdirTemp("", "pcs-tray-ui")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for end := time.Now().Add(15 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
			time.Sleep(250 * time.Millisecond)
		}
	})
	agent, tray := filepath.Join(dir, "pcs-agent.exe"), filepath.Join(dir, "pcs-tray.exe")
	for _, b := range [][]string{{agent, "../pcs-agent"}, {tray, "."}} {
		if out, err := exec.Command("go", "build", "-o", b[0], b[1]).CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v %s", b[1], err, out)
		}
	}
	home := filepath.Join(dir, "home")
	env := append(os.Environ(), "PCS_HOME="+home)
	run := func(bin string, args ...string) *exec.Cmd { c := exec.Command(bin, args...); c.Env = env; return c }
	run(agent, "creds", "init").Run()
	keeper := run(agent, "run")
	if err := keeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { keeper.Process.Kill(); keeper.Wait() }()
	pid := func() int {
		out, err := run(agent, "status").Output()
		if err != nil {
			return 0
		}
		var s struct{ PID int }
		json.Unmarshal(out, &s)
		return s.PID
	}
	var first int
	for end := time.Now().Add(20 * time.Second); first == 0 && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		first = pid()
	}
	if first == 0 {
		t.Fatal("agent not up")
	}
	trayProc := run(tray)
	window := run(tray, "window")
	if err := trayProc.Start(); err != nil {
		t.Fatal(err)
	}
	if err := window.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(4 * time.Second)
	window.Process.Kill()
	trayProc.Process.Kill()
	window.Wait()
	trayProc.Wait()
	time.Sleep(time.Second)
	if got := pid(); got != first {
		t.Fatalf("agent changed after the UI closed: pid %d -> %d", first, got)
	}
}

func TestDashboardOpensOnlyAllowedPages(t *testing.T) {
	ok := []string{
		"https://my.pcloud.com/",
		"https://github.com/ZabianGaming/Stratus/releases/tag/v0.1.1",
		"http://127.0.0.1:53682/auth?state=abc",
	}
	bad := []string{
		"https://github.com/someone/else/releases/tag/v1",
		"https://github.com/ZabianGaming/Stratus/releases.evil.com/",
		"https://github.com/ZabianGaming/Stratus/releases/tag/v1\" onclick",
		"file:///C:/Windows/System32/calc.exe",
		"https://github.com/ZabianGaming/Stratus/releases/x y",
	}
	for _, u := range ok {
		if !webURLAllowed(u) {
			t.Errorf("refused %s", u)
		}
	}
	for _, u := range bad {
		if webURLAllowed(u) {
			t.Errorf("allowed %s", u)
		}
	}
}

func TestExplorerLineQuotesOnlyThePath(t *testing.T) {
	if got := explorerLine(`P:\My Photos\a, b.jpg`, false); got != `explorer.exe /select,"P:\My Photos\a, b.jpg"` {
		t.Errorf("file: %s", got)
	}
	if got := explorerLine(`P:\a, b`, true); got != `explorer.exe "P:\a, b"` {
		t.Errorf("folder: %s", got)
	}
	if got := explorerLine(`P:\`, true); got != `explorer.exe P:\` {
		t.Errorf("drive: %s", got)
	}
}

// A drive that does not answer yet is not reported as a folder Stratus does not know.
func TestOpenSaysWhenTheDriveIsNotReady(t *testing.T) {
	var s agentStatus
	if err := json.Unmarshal([]byte(`{"mounts":[{"name":"pcloud","letter":"Q","state":"starting"}]}`), &s); err != nil {
		t.Fatal(err)
	}
	gone := func(string) bool { return false }
	if m := driveNotReady(`q:\Photos\a.jpg`, &s, gone); !strings.Contains(m, "Q: is still starting") {
		t.Errorf("starting: %q", m)
	}
	s.Mounts[0].State = "running"
	if m := driveNotReady(`Q:\`, &s, gone); !strings.Contains(m, "Q: is not answering") {
		t.Errorf("not answering: %q", m)
	}
	// The drive is there (the item is not), another drive, or no status: no claim.
	if m := driveNotReady(`Q:\gone.txt`, &s, func(string) bool { return true }); m != "" {
		t.Errorf("drive up: %q", m)
	}
	if m := driveNotReady(`C:\Windows`, &s, gone); m != "" {
		t.Errorf("another drive: %q", m)
	}
	if m := driveNotReady(`Q:\`, nil, gone); m != "" {
		t.Errorf("no agent: %q", m)
	}
}
