// Command stratus-setup is Stratus-Setup-<version>.exe (ADR-0013): it carries
// the release payload and installs or updates per user, without admin rights.
//
//	Stratus-Setup.exe            interactive install or update
//	Stratus-Setup.exe --update   quiet update started by the agent; result in
//	                             %LOCALAPPDATA%\PcloudSync\agent\update-result.json
package main

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/install"
	"pcloudsync/internal/logrot"
)

//go:embed payload
var payloadFS embed.FS

const (
	mbOK           = 0x0
	mbYesNo        = 0x4
	mbIconError    = 0x10
	mbIconQuestion = 0x20
	mbIconInfo     = 0x40
	idYes          = 6
)

func box(msg string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString("Stratus Setup")
	m, _ := syscall.UTF16PtrFromString(msg)
	r, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0,
		uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
	return int(r)
}

// UpdateResult is what the agent shows after an update it started.
type UpdateResult struct {
	Time       time.Time `json:"time"`
	Version    string    `json:"version"`
	OK         bool      `json:"ok"`
	RolledBack bool      `json:"rolled_back,omitempty"`
	InApp      bool      `json:"in_app,omitempty"` // started by the agent's updater: the new tray opens the dashboard
	Error      string    `json:"error,omitempty"`
}

func payload() (*zip.Reader, string, error) {
	b, err := payloadFS.ReadFile("payload/payload.zip")
	if err != nil {
		return nil, "", errors.New("this is a development build of Setup without a payload; use scripts/build-release.sh")
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, "", err
	}
	for _, f := range zr.File {
		if f.Name == install.FilesName {
			rc, err := f.Open()
			if err != nil {
				return nil, "", err
			}
			var files install.Files
			err = json.NewDecoder(rc).Decode(&files)
			rc.Close()
			return zr, files.Version, err
		}
	}
	return nil, "", fmt.Errorf("payload has no %s", install.FilesName)
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	update := len(args) > 0 && args[0] == "--update"
	logDir := filepath.Join(agentpath.Home(), "logs")
	os.MkdirAll(logDir, 0o700)
	lg := &logrot.File{Path: filepath.Join(logDir, "setup.log")}
	defer lg.Close()
	logf := func(s string) { fmt.Fprintf(lg, "%s %s\n", time.Now().Format(time.RFC3339), s) }

	zr, version, err := payload()
	if err != nil {
		logf("setup: " + err.Error())
		if !update {
			box(err.Error(), mbOK|mbIconError)
		}
		return 1
	}
	l := install.Layout{Root: install.DefaultRoot()}
	if !update {
		action := "Install Stratus " + version
		if cur := l.Current(); cur != "" {
			action = "Update Stratus from " + cur + " to " + version
		}
		msg := action + "?\n\nIt installs for your Windows account only, in " + l.Root +
			", and starts at sign-in. Existing settings, the pCloud login and synced folders are kept. " +
			"Stratus closes briefly; a sync that is running resumes afterwards."
		if box(msg, mbYesNo|mbIconQuestion) != idYes {
			return 0
		}
	}
	logf("setup " + version + " starting (update=" + fmt.Sprint(update) + ")")
	res, err := install.Install(zr, install.Options{Layout: l, StopEverywhere: true, Log: logf})
	out := UpdateResult{Time: time.Now(), Version: version, OK: err == nil, RolledBack: res.RolledBack, InApp: update}
	if err != nil {
		out.Error = err.Error()
		logf("setup failed: " + err.Error())
	}
	if b, jerr := json.Marshal(out); jerr == nil {
		os.WriteFile(filepath.Join(agentpath.Home(), "update-result.json"), b, 0o600)
	}
	if update {
		if err != nil {
			return 1
		}
		return 0
	}
	if err != nil {
		box("Stratus "+version+" was not installed: "+err.Error()+"\n\nDetails: "+lg.Path, mbOK|mbIconError)
		return 1
	}
	done := "Stratus " + version + " is installed and running. Find it in the Start menu and the notification area."
	if res.Previous != "" && !strings.EqualFold(res.Previous, version) {
		done = "Stratus was updated to " + version + "."
	}
	box(done, mbOK|mbIconInfo)
	return 0
}
