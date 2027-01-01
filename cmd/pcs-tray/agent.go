package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/ipc"
)

// allowed is the complete list of agent calls the dashboard may make.
var allowed = map[string]bool{
	"status": true, "journal": true, "conflicts": true, "conflict-resolve": true, "diagnostics": true,
	"inventory": true, "settings-get": true, "settings-check": true, "settings-save": true,
	"pair": true, "approve-deletes": true, "policy-report": true,
	"login-start": true, "login-status": true, "login-cancel": true, "logout": true,
	"remote-folders": true, "remote-mark": true, "update-check": true, "update-install": true,
	"sync-pause": true, "sync-remove": true, "remote-mkdir": true, "remote-size": true, "account-usage": true, "account-info": true, "cache-status": true, "cache-save": true, "cache-clear": true, "trash-list": true, "trash-login": true, "trash-logout": true, "trash-weblogin": true, "trash-clear": true, "trash-clear-status": true, "trash-clear-cancel": true, "netdrive-status": true, "netdrive-enable": true, "netdrive-disable": true, "netdrive-retry": true, "drive-search": true, "drive-sizes": true, "drive-duplicates": true,
}

func agentCall(method string, params json.RawMessage) (json.RawMessage, error) {
	if !allowed[method] {
		return nil, errors.New("not allowed: " + method)
	}
	pipe, err := agentpath.Pipe()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var p any
	if len(params) > 0 {
		p = params
	}
	var out json.RawMessage
	err = ipc.Call(ctx, pipe, method, p, &out)
	return out, err
}

type agentStatus struct {
	Summary struct {
		State   string   `json:"state"`
		Reasons []string `json:"reasons"`
	} `json:"summary"`
	Roots []struct {
		Name, Local, Letter string
	} `json:"roots"`
	Pairs []struct {
		Name, Local, Letter string
	} `json:"pairs"`
	Mounts []struct {
		Name, Letter, State string
	} `json:"mounts"`
	Update struct {
		Available *struct {
			Version string `json:"version"`
		} `json:"available"`
	} `json:"update"`
}

// quitAgent asks the agent to stop syncing and exit (tray "Quit Stratus").
// Only the tray makes this call; it is not in the dashboard's allow-list.
func quitAgent() error {
	pipe, err := agentpath.Pipe()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return ipc.Call(ctx, pipe, "quit", nil, nil)
}

func fetchStatus() (*agentStatus, error) {
	raw, err := agentCall("status", nil)
	if err != nil {
		return nil, err
	}
	var s agentStatus
	return &s, json.Unmarshal(raw, &s)
}

// openablePath allows only synced folders, their drive letters and the
// agent's diagnostics folder, so the page can never open arbitrary programs.
func openablePath(p string) (string, bool) {
	p = filepath.Clean(p)
	if _, err := os.Stat(p); err != nil {
		return "", false
	}
	var roots []string
	if s, err := fetchStatus(); err == nil {
		for _, r := range s.Roots {
			roots = append(roots, r.Local, r.Letter+`:\`)
		}
		for _, r := range s.Pairs {
			roots = append(roots, r.Local, r.Letter+`:\`)
		}
		for _, m := range s.Mounts {
			roots = append(roots, m.Letter+`:\`)
		}
	}
	roots = append(roots, filepath.Join(agentpath.Home(), "diagnostics"))
	lp := strings.ToLower(p)
	for _, r := range roots {
		if len(r) < 3 {
			continue
		}
		lr := strings.ToLower(filepath.Clean(r))
		if lp == lr || strings.HasPrefix(lp, strings.TrimSuffix(lr, `\`)+`\`) {
			return p, true
		}
	}
	return "", false
}

// driveNotReady says that p is on one of Stratus's drives and the drive does not
// answer, or "" when that is not why p cannot be opened.
func driveNotReady(p string, s *agentStatus, exists func(string) bool) string {
	if s == nil {
		return ""
	}
	for _, m := range s.Mounts {
		if m.Letter == "" || !strings.EqualFold(filepath.VolumeName(p), m.Letter+":") || exists(m.Letter+`:\`) {
			continue
		}
		if m.State == "starting" {
			return "the network drive " + m.Letter + ": is still starting; try again in a moment"
		}
		return "the network drive " + m.Letter + ": is not answering; its state is on the Network Drive page"
	}
	return ""
}

func openInExplorer(asked string) error {
	p, ok := openablePath(asked)
	if !ok {
		s, _ := fetchStatus()
		if why := driveNotReady(asked, s, func(d string) bool { _, err := os.Stat(d); return err == nil }); why != "" {
			return errors.New(why)
		}
		return errors.New("that location is not one of your synced folders")
	}
	fi, err := os.Stat(p)
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "explorer.exe"))
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: explorerLine(p, err != nil || fi.IsDir())}
	return cmd.Start()
}

// explorerLine opens a folder or selects a file. Explorer reads its own command
// line: only the path may be quoted, or a name with a comma or space is misread.
func explorerLine(p string, folder bool) string {
	if folder && strings.HasSuffix(p, `\`) { // a drive: `"P:\"` would escape the quote
		return "explorer.exe " + p
	}
	if folder {
		return `explorer.exe "` + p + `"`
	}
	return `explorer.exe /select,"` + p + `"`
}

// webAllowed lists the only pages the dashboard may open: pCloud's website,
// rclone's local sign-in link (which redirects to pCloud) and Stratus release
// notes on GitHub.
var webAllowed = []string{
	"https://my.pcloud.com/",
	"https://e.pcloud.com/",
	"http://127.0.0.1:53682/auth?state=",
	"https://github.com/ZabianGaming/Stratus/releases/",
	"https://winfsp.dev/rel/", // WinFsp, which the network drive needs (ADR-0019)
}

func webURLAllowed(url string) bool {
	if strings.ContainsAny(url, " \t\r\n\"<>") {
		return false
	}
	for _, p := range webAllowed {
		if strings.HasPrefix(url, p) {
			return true
		}
	}
	return false
}

func openWeb(url string) error {
	if !webURLAllowed(url) {
		return errors.New("only pCloud's website and Stratus release notes can be opened")
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "rundll32.exe"), "url.dll,FileProtocolHandler", url)
	return cmd.Start()
}

// startAgent launches the keeper detached (normally Task Scheduler does this).
func startAgent() error {
	exe, _ := os.Executable()
	agent := filepath.Join(filepath.Dir(exe), "pcs-agent.exe")
	cmd := exec.Command(agent, "run")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x00000008 | 0x00000200} // DETACHED_PROCESS | NEW_PROCESS_GROUP
	return cmd.Start()
}
