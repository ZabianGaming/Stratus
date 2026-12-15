// Command pcs-launch is Stratus.exe, the stable entry point (ADR-0013). It
// holds almost no logic: it finds the active version and starts it.
//
//	Stratus.exe              start the agent, tray and dashboard, then exit
//	Stratus.exe agent        run the agent keeper and wait (logon task)
//	Stratus.exe tray         run the tray and wait (logon task)
//	Stratus.exe rollback     switch back to the previous version
//	Stratus.exe uninstall [--quiet]
//
// Installed, it sits in %LOCALAPPDATA%\Programs\Stratus next to `current` and
// `versions\`. In the development tree (scripts/build-app.sh) the binaries are
// in app\ next to it.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"pcloudsync/internal/install"
)

const (
	detachedProcess = 0x00000008
	newProcessGroup = 0x00000200
	appDir          = "app"
	mbOK            = 0x0
	mbYesNo         = 0x4
	mbIconError     = 0x10
	mbIconQuestion  = 0x20
	mbIconInfo      = 0x40
	idYes           = 6
)

// binaries returns the agent and tray for a launcher at exe: the active
// version when installed, otherwise the development app\ folder.
func binaries(exe string) (agent, tray string) {
	l := install.Layout{Root: filepath.Dir(exe)}
	if l.Current() != "" {
		if a, t, err := l.Binaries(); err == nil {
			return a, t
		}
	}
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

// runWait runs exe and returns its exit code (for the logon tasks, so Task
// Scheduler's restart-on-failure sees the real process end).
func runWait(exe string, args ...string) int {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = startAttr()
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 1
	}
	return 0
}

func box(msg string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(install.Product)
	m, _ := syscall.UTF16PtrFromString(msg)
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0,
		uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
	return int(r)
}

func fail(msg string) int {
	box(msg, mbOK|mbIconError)
	return 1
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	self, err := os.Executable()
	if err != nil {
		return fail("Cannot locate Stratus: " + err.Error())
	}
	agent, tray := binaries(self)
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	quiet := len(args) > 1 && args[1] == "--quiet"
	opts := install.Options{Layout: install.Layout{Root: filepath.Dir(self)}}
	switch mode {
	case "agent":
		return runWait(agent, "run")
	case "tray":
		return runWait(tray)
	case "rollback":
		if box("Go back to the previous version of Stratus? Settings and files are not changed.", mbYesNo|mbIconQuestion) != idYes {
			return 0
		}
		v, err := install.Rollback(opts)
		if err != nil {
			return fail("Could not go back: " + err.Error())
		}
		box("Stratus "+v+" is running again.", mbOK|mbIconInfo)
		return 0
	case "uninstall":
		msg := "Remove Stratus from this PC?\n\nYour synced folders, settings and pCloud login are kept " +
			"(in " + install.UserDataDir() + "). Nothing in pCloud changes."
		if install.SettingsHasCloudFilesRoots() {
			msg += "\n\nCloud Files folders: files that are only in the cloud will not open until Stratus is installed again; files already on this PC stay usable."
		}
		if !quiet && box(msg, mbYesNo|mbIconQuestion) != idYes {
			return 0
		}
		if err := install.Uninstall(opts); err != nil {
			if !quiet {
				fail("Uninstall did not finish: " + err.Error())
			}
			return 1
		}
		if !quiet {
			box("Stratus was removed. Your files and settings are still on this PC.", mbOK|mbIconInfo)
		}
		return 0
	case "":
	default:
		return fail("Unknown option: " + mode)
	}
	for _, p := range []string{agent, tray} {
		if _, err := os.Stat(p); err != nil {
			return fail("Missing " + p + ".\nReinstall Stratus (or run scripts/build-app.sh in the development tree).")
		}
	}
	if dir := otherCopy(filepath.Dir(self)); dir != "" {
		return fail(otherCopyMessage(dir))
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
