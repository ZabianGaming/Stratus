package install

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"

	"pcloudsync/internal/task"
	"pcloudsync/internal/winfs"
)

// System is what an installation registers with Windows. Suffix makes every
// name unique so tests never touch the real tasks, shortcut or uninstall entry.
type System struct {
	Suffix     string
	NoShortcut bool
	Fake       bool // unit tests: register nothing with Windows
}

func (s System) agentTask() string { return task.Name + s.Suffix }
func (s System) trayTask() string  { return task.TrayName + s.Suffix }
func (s System) uninstallKey() string {
	return `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + Product + s.Suffix
}
func (s System) shortcut() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, Product+s.Suffix+".lnk")
}

func hidden(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

// Register creates the logon tasks (through the stable launcher), the Start
// menu shortcut and the Apps & features entry, and removes pre-rename tasks.
func (s System) Register(l Layout, version string, sizeKB uint32) error {
	if s.Fake {
		return nil
	}
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		return err
	}
	if err := task.InstallArgs(s.agentTask(), l.Launcher(), "agent", sid); err != nil {
		return err
	}
	if err := task.InstallArgs(s.trayTask(), l.Launcher(), "tray", sid); err != nil {
		return err
	}
	if s.Suffix == "" {
		task.Uninstall(task.LegacyName) // absent on most PCs
		task.Uninstall(task.LegacyTrayName)
	}
	if !s.NoShortcut {
		if err := makeShortcut(s.shortcut(), l.Launcher()); err != nil {
			return fmt.Errorf("start menu shortcut: %w", err)
		}
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, s.uninstallKey(), registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	for name, v := range map[string]string{
		"DisplayName": Product, "DisplayVersion": version, "Publisher": Product,
		"InstallLocation": l.Root, "DisplayIcon": l.Launcher(),
		"UninstallString":      `"` + l.Launcher() + `" uninstall`,
		"QuietUninstallString": `"` + l.Launcher() + `" uninstall --quiet`,
		"URLInfoAbout":         "https://github.com/ZabianGaming/Stratus",
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return err
		}
	}
	k.SetDWordValue("NoModify", 1)
	k.SetDWordValue("NoRepair", 1)
	k.SetDWordValue("EstimatedSize", sizeKB)
	return nil
}

// Unregister removes everything Register created. Missing pieces are fine.
func (s System) Unregister() {
	if s.Fake {
		return
	}
	task.Uninstall(s.agentTask())
	task.Uninstall(s.trayTask())
	if s.Suffix == "" {
		task.Uninstall(task.LegacyName)
		task.Uninstall(task.LegacyTrayName)
	}
	os.Remove(s.shortcut())
	registry.DeleteKey(registry.CURRENT_USER, s.uninstallKey())
}

// StartAgent runs the agent and tray logon tasks now.
func (s System) StartAgent() error {
	schtasks := filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe")
	if out, err := hidden(exec.Command(schtasks, "/Run", "/TN", s.agentTask())).CombinedOutput(); err != nil {
		return fmt.Errorf("start agent task: %v: %s", err, strings.TrimSpace(string(out)))
	}
	hidden(exec.Command(schtasks, "/Run", "/TN", s.trayTask())).Run() // the tray is optional
	return nil
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func makeShortcut(lnk, target string) error {
	script := "$s=(New-Object -ComObject WScript.Shell).CreateShortcut(" + psQuote(lnk) + ");" +
		"$s.TargetPath=" + psQuote(target) + ";$s.WorkingDirectory=" + psQuote(filepath.Dir(target)) + ";" +
		"$s.Description='Stratus: pCloud sync';$s.Save()"
	ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	out, err := hidden(exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", script)).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// scheduleRemoval deletes root a few seconds after this process exits.
func scheduleRemoval(root string) error {
	cmdExe := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	cmd := exec.Command(cmdExe)
	// cmd.exe does not understand Go's argument quoting: pass the line verbatim.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000008 | 0x00000200,
		CmdLine: `"` + cmdExe + `" /c ping -n 4 127.0.0.1 >nul & rmdir /s /q "` + root + `"`}
	return cmd.Start()
}
