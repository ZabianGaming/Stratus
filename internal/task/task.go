// Package task registers the per-user logon task that starts the agent keeper
// (ADR-0006). Not elevated; restarted by Task Scheduler on failure (minimum
// interval is 1 minute, which is why the keeper itself restarts the agent core
// within seconds). Registration uses schtasks.exe with an XML definition.
package task

import (
	"bytes"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

const (
	Name     = `Stratus Agent`
	TrayName = `Stratus Tray`

	// Names used before the Stratus rename (Phase 6); the installer removes them.
	LegacyName     = `PcloudSync Agent`
	LegacyTrayName = `PcloudSync Tray`
)

const tmpl = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Stratus agent (per-user)</Description></RegistrationInfo>
  <Triggers>
    <LogonTrigger><Enabled>true</Enabled><UserId>{{SID}}</UserId><Delay>PT10S</Delay></LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author"><UserId>{{SID}}</UserId><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>7</Priority>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>{{EXE}}</Command>{{ARGS}}</Exec>
  </Actions>
</Task>
`

func esc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// Definition returns the agent task XML (pcs-agent run).
func Definition(exe, sid string) []byte { return DefinitionArgs(exe, "run", sid) }

// DefinitionArgs returns the task XML as UTF-16LE with BOM, as schtasks expects.
func DefinitionArgs(exe, args, sid string) []byte {
	a := ""
	if args != "" {
		a = "<Arguments>" + esc(args) + "</Arguments>"
	}
	s := strings.NewReplacer("{{SID}}", esc(sid), "{{EXE}}", esc(exe), "{{ARGS}}", a).Replace(tmpl)
	u := utf16.Encode([]rune(s))
	out := []byte{0xFF, 0xFE}
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

// Install creates or replaces the agent task. name lets tests use a throwaway task.
func Install(name, exe, sid string) error { return InstallArgs(name, exe, "run", sid) }

// InstallArgs creates or replaces a logon task running exe with args.
func InstallArgs(name, exe, args, sid string) error {
	f, err := os.CreateTemp("", "pcs-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	f.Write(DefinitionArgs(exe, args, sid))
	f.Close()
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe"),
		"/Create", "/TN", name, "/XML", f.Name(), "/F").CombinedOutput()
	if err != nil {
		return &Error{Op: "create", Out: string(out), Err: err}
	}
	return nil
}

func Uninstall(name string) error {
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe"),
		"/Delete", "/TN", name, "/F").CombinedOutput()
	if err != nil {
		return &Error{Op: "delete", Out: string(out), Err: err}
	}
	return nil
}

// Query returns schtasks' XML for the task (UTF-16 decoded by schtasks as text).
func Query(name string) (string, error) {
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "schtasks.exe"),
		"/Query", "/TN", name, "/XML").CombinedOutput()
	if err != nil {
		return "", &Error{Op: "query", Out: string(out), Err: err}
	}
	return string(out), nil
}

type Error struct {
	Op, Out string
	Err     error
}

func (e *Error) Error() string { return "schtasks " + e.Op + ": " + e.Err.Error() + ": " + e.Out }
