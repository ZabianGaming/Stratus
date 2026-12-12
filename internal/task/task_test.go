package task

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"pcloudsync/internal/winfs"
)

func decode(b []byte) string {
	u := make([]uint16, 0, len(b)/2)
	for i := 2; i+1 < len(b); i += 2 { // skip BOM
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}

func TestTaskXMLIsPerUserUnelevatedAndRestarts(t *testing.T) {
	b := Definition(`C:\Users\A B\AppData\Local\Programs\pcloud-sync\pcs-agent.exe`, "S-1-5-21-1-2-3-1001")
	if b[0] != 0xFF || b[1] != 0xFE {
		t.Fatal("schtasks needs UTF-16LE with BOM")
	}
	s := decode(b)
	if err := xml.Unmarshal([]byte(strings.Replace(s, `encoding="UTF-16"`, "", 1)), new(any)); err != nil {
		t.Fatalf("invalid XML: %v", err)
	}
	for _, want := range []string{
		"<LogonTrigger>", "<UserId>S-1-5-21-1-2-3-1001</UserId>", "<LogonType>InteractiveToken</LogonType>",
		"<RunLevel>LeastPrivilege</RunLevel>", "<RestartOnFailure>", "<Interval>PT1M</Interval>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", "<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>",
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>", "<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		`<Command>C:\Users\A B\AppData\Local\Programs\pcloud-sync\pcs-agent.exe</Command>`, "<Arguments>run</Arguments>",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(s, "HighestAvailable") {
		t.Error("task requests elevation")
	}
}

func TestDefinitionEscapesXML(t *testing.T) {
	s := decode(Definition(`C:\a&b<c>\pcs-agent.exe`, "S-1"))
	if !strings.Contains(s, `C:\a&amp;b&lt;c&gt;\pcs-agent.exe`) {
		t.Fatal("path not XML-escaped")
	}
}

// Registers and removes a throwaway task. Opt-in: it changes Task Scheduler.
func TestInstallQueryUninstallLive(t *testing.T) {
	if os.Getenv("PCS_LIVE_TASK") != "1" {
		t.Skip("set PCS_LIVE_TASK=1 to register a throwaway task")
	}
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	name := "PcloudSync AgentTest"
	if err := Install(name, filepath.Join(os.Getenv("SystemRoot"), "System32", "whoami.exe"), sid); err != nil {
		t.Fatal(err)
	}
	defer Uninstall(name)
	q, err := Query(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"LogonTrigger", "InteractiveToken", "PT1M"} {
		if !strings.Contains(q, want) {
			t.Errorf("registered task lacks %s", want)
		}
	}
	// LeastPrivilege is the default and schtasks omits it on export.
	if strings.Contains(q, "HighestAvailable") {
		t.Error("registered task is elevated")
	}
	if err := Uninstall(name); err != nil {
		t.Fatal(err)
	}
	if _, err := Query(name); err == nil {
		t.Fatal("task still registered after uninstall")
	}
}

func TestTrayTaskHasNoArguments(t *testing.T) {
	s := decode(DefinitionArgs(`C:\x\pcs-tray.exe`, "", "S-1"))
	if strings.Contains(s, "<Arguments>") || !strings.Contains(s, `<Command>C:\x\pcs-tray.exe</Command>`) {
		t.Fatalf("tray task: %s", s)
	}
}
