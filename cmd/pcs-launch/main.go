// Command pcs-launch is the double-click entry point ("pCloud Sync.exe" at the
// repository root, built by scripts/build-app.sh). It holds no logic of its
// own: it starts the agent keeper, the tray and the dashboard from the app\
// folder next to it, then exits. Each of those is single-instance, so
// launching again only brings the dashboard to the front.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	detachedProcess = 0x00000008
	newProcessGroup = 0x00000200
	appDir          = "app"
	mbIconError     = 0x10
	mbOK            = 0x0
)

// binaries returns the agent and tray paths for a launcher at exe.
func binaries(exe string) (agent, tray string) {
	dir := filepath.Join(filepath.Dir(exe), appDir)
	return filepath.Join(dir, "pcs-agent.exe"), filepath.Join(dir, "pcs-tray.exe")
}

// start launches exe detached. It never passes SW_HIDE: GUI children (the
// dashboard) would inherit it as their initial show state and open invisible.
// DETACHED_PROCESS alone keeps the console agent from opening a console.
func start(exe string, args ...string) error {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = startAttr()
	return cmd.Start()
}

func startAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachedProcess | newProcessGroup}
}

func fail(msg string) int {
	t, _ := syscall.UTF16PtrFromString("pCloud Sync")
	m, _ := syscall.UTF16PtrFromString(msg)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0,
		uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbOK|mbIconError)
	return 1
}

func main() { os.Exit(run()) }

func run() int {
	self, err := os.Executable()
	if err != nil {
		return fail("Cannot locate pCloud Sync: " + err.Error())
	}
	agent, tray := binaries(self)
	for _, p := range []string{agent, tray} {
		if _, err := os.Stat(p); err != nil {
			return fail("Missing " + p + ".\nRun scripts/build-app.sh to rebuild the app folder.")
		}
	}
	// Order matters little: the tray shows "agent not running" until the keeper is up.
	if err := start(agent, "run"); err != nil {
		return fail("Could not start the sync agent: " + err.Error())
	}
	if err := start(tray); err != nil {
		return fail("Could not start the tray icon: " + err.Error())
	}
	if err := start(tray, "window"); err != nil {
		return fail("Could not open the dashboard: " + err.Error())
	}
	return 0
}
