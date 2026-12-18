package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/conflicts"
	"pcloudsync/internal/creds"
	"pcloudsync/internal/diag"
	"pcloudsync/internal/health"
	"pcloudsync/internal/journal"
	"pcloudsync/internal/login"
	"pcloudsync/internal/pairs"
	"pcloudsync/internal/policy"
	"pcloudsync/internal/winfs"
)

// exitRestart asks the keeper to restart the core at once (settings changed);
// it is a supervisor CleanRestartCode and never counts as a crash.
const exitRestart = 75

// exitQuit asks the keeper to stop for good: the owner quit Stratus from the
// tray. The keeper then exits 0, so Task Scheduler does not restart it; it
// starts again at the next sign-in or when Stratus is opened (ADR-0015).
const exitQuit = 76

func summarize(auth string, roots []rootStatus, mounts []mountStatus, ps []pairState) health.Summary {
	in := health.Input{Auth: auth}
	for _, r := range roots {
		in.Roots = append(in.Roots, health.Item{Name: r.Name, Kind: "root", State: r.State, Busy: r.Phase == "syncing" || r.PendingCount > 0, Paused: r.Paused})
	}
	for _, m := range mounts {
		in.Mounts = append(in.Mounts, health.Item{Name: m.Name, Kind: "mount", State: m.State})
	}
	for _, p := range ps {
		in.Pairs = append(in.Pairs, health.Item{Name: p.Name, Kind: "pair", State: p.State, Paused: p.Paused})
	}
	return health.Summarize(in)
}

func syncedFolders(cfg settings) []string {
	var out []string
	for _, r := range cfg.Roots {
		out = append(out, r.Local)
	}
	for _, p := range cfg.Pairs {
		out = append(out, p.Local)
	}
	return out
}

func conflictsList(cfg settings) (any, error) {
	return conflicts.Find(syncedFolders(cfg), 500)
}

func conflictResolve(cfg settings, rec journalRecorder, raw json.RawMessage) (any, error) {
	var p struct {
		Path   string           `json:"path"`
		Action conflicts.Action `json:"action"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if err := conflicts.Resolve(syncedFolders(cfg), p.Path, p.Action); err != nil {
		return nil, err
	}
	rec.Record("conflict-resolved", string(p.Action), p.Path)
	return map[string]bool{"ok": true}, nil
}

func diagnostics(status func() any, j *journal.Journal) (any, error) {
	st, _ := json.MarshalIndent(status(), "", "  ")
	ev, _ := j.Recent(1000)
	evb, _ := json.MarshalIndent(ev, "", "  ")
	profile, _ := os.UserHomeDir()
	name := ""
	if u, err := user.Current(); err == nil {
		name = u.Username
		if i := strings.LastIndex(name, `\`); i >= 0 {
			name = name[i+1:]
		}
	}
	out := filepath.Join(home(), "diagnostics", "pcs-diagnostics-"+time.Now().Format("20060102-150405")+".zip")
	err := diag.Bundle(out, diag.Sources{Home: home(), Profile: profile, User: name,
		Extra: map[string][]byte{"status.json": st, "journal.json": evb},
		Info:  map[string]string{"agent": version, "windows": windowsVersion()}})
	if err != nil {
		return nil, err
	}
	return map[string]string{"path": out}, nil
}

func windowsVersion() string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

// checkSettings validates a whole settings document without applying it.
func checkSettings(cfg settings) map[string]any {
	errs := map[string]any{}
	rootErrs := validateRoots(cfg.Roots)
	var scopes []pairs.RootScope
	for _, r := range cfg.Roots {
		var ex []string
		for _, p := range r.Policies {
			if p.Policy == policy.Exclude {
				ex = append(ex, p.Path)
			}
		}
		scopes = append(scopes, pairs.RootScope{Local: r.Local, Remote: r.Remote, Excluded: ex})
	}
	pairErrs := pairs.Validate(cfg.Pairs, scopes)
	mountErrs := map[string]string{}
	for _, m := range cfg.Mounts {
		if err := m.Validate(); err != nil {
			mountErrs[m.Name] = err.Error()
		}
	}
	letters := map[string]string{}
	var general []string
	claim := func(l, owner string) {
		l = strings.ToUpper(l)
		if l == "" {
			return
		}
		if o, dup := letters[l]; dup {
			general = append(general, fmt.Sprintf("drive letter %s is used by both %s and %s", l, o, owner))
		}
		letters[l] = owner
	}
	for _, r := range cfg.Roots {
		claim(r.Letter, "root "+r.Name)
	}
	for _, m := range cfg.Mounts {
		claim(m.Letter, "cloud drive "+m.Name)
	}
	for _, p := range cfg.Pairs {
		claim(p.Letter, "pair "+p.Name)
	}
	general = append(general, cacheProblems(cfg)...)
	ok := len(rootErrs) == 0 && len(pairErrs) == 0 && len(mountErrs) == 0 && len(general) == 0
	errs["ok"] = ok
	errs["roots"], errs["pairs"], errs["mounts"], errs["general"] = rootErrs, pairErrs, mountErrs, general
	return errs
}

func settingsCheck(raw json.RawMessage) (any, error) {
	var cfg settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return checkSettings(cfg), nil
}

// settingsSave validates, keeps the previous file as settings.json.bak, writes
// atomically, and asks for a core restart so the new settings take effect.
func settingsSave(raw json.RawMessage, rec journalRecorder, restart func()) (any, error) {
	var cfg settings
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if err := lockedFieldsUnchanged(cfg); err != nil {
		return nil, err
	}
	if chk := checkSettings(cfg); chk["ok"] != true {
		b, _ := json.Marshal(chk)
		return nil, errors.New("settings rejected: " + string(b))
	}
	path := filepath.Join(home(), "settings.json")
	if old, err := os.ReadFile(path); err == nil {
		if err := winfs.WriteFileAtomic(path+".bak", old); err != nil {
			return nil, err
		}
	}
	pretty, _ := json.MarshalIndent(json.RawMessage(raw), "", "  ")
	if err := winfs.WriteFileAtomic(path, pretty); err != nil {
		return nil, err
	}
	rec.Record("settings-saved", "", "core restarting to apply")
	go func() { time.Sleep(300 * time.Millisecond); restart() }()
	return map[string]bool{"saved": true}, nil
}

// lockedFieldsUnchanged refuses IPC changes to the programs the agent runs and
// to the lease API endpoint (which receives the pCloud token). Anything that can
// reach the pipe, including a compromised dashboard page, could otherwise turn
// settings-save into running an arbitrary program or sending the token
// elsewhere. These fields can still be changed by editing settings.json.
func lockedFieldsUnchanged(cfg settings) error {
	var cur settings
	if b, err := os.ReadFile(filepath.Join(home(), "settings.json")); err == nil {
		if err := json.Unmarshal(b, &cur); err != nil {
			return fmt.Errorf("current settings.json is unreadable: %w", err)
		}
	}
	for _, f := range []struct{ name, old, new string }{
		{"rclone", cur.Rclone, cfg.Rclone}, {"engine", cur.Engine, cfg.Engine}, {"lease_api_url", cur.LeaseAPIURL, cfg.LeaseAPIURL},
	} {
		if f.old != f.new {
			return fmt.Errorf("settings: %q can only be changed by editing settings.json", f.name)
		}
	}
	return nil
}

func settingsGet() (any, error) {
	b, err := os.ReadFile(filepath.Join(home(), "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

type driveInfo struct {
	Letter    string `json:"letter"`
	Type      string `json:"type"`
	Label     string `json:"label,omitempty"`
	FreeBytes uint64 `json:"free_bytes,omitempty"`
	Total     uint64 `json:"total_bytes,omitempty"`
}

// inventory is read-only: drives, free space and whether the official
// client is present, for the migration wizard.
func inventory(cfg settings) (any, error) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, err
	}
	var drives []driveInfo
	var free []string
	for i := 0; i < 26; i++ {
		l := string(rune('A' + i))
		if mask&(1<<i) == 0 {
			if i >= 3 && l != "P" {
				free = append(free, l)
			}
			continue
		}
		if l == "P" {
			// The official client's drive: listed, never inspected or suggested.
			drives = append(drives, driveInfo{Letter: l, Type: "official-pcloud", Label: "pCloud Drive (official app, untouched)"})
			continue
		}
		root := l + `:\`
		p, _ := windows.UTF16PtrFromString(root)
		d := driveInfo{Letter: l}
		switch windows.GetDriveType(p) {
		case windows.DRIVE_FIXED:
			d.Type = "fixed"
		case windows.DRIVE_REMOVABLE:
			d.Type = "removable"
		case windows.DRIVE_REMOTE:
			d.Type = "network"
		case windows.DRIVE_CDROM:
			d.Type = "optical"
		default:
			d.Type = "other"
		}
		if d.Type == "fixed" || d.Type == "removable" {
			var avail, total, totalFree uint64
			if windows.GetDiskFreeSpaceEx(p, &avail, &total, &totalFree) == nil {
				d.FreeBytes, d.Total = avail, total
			}
			label := make([]uint16, 261)
			if windows.GetVolumeInformation(p, &label[0], uint32(len(label)), nil, nil, nil, nil, 0) == nil {
				d.Label = windows.UTF16ToString(label)
			}
		}
		drives = append(drives, d)
	}
	return map[string]any{"drives": drives, "free_letters": free,
		"official_client_running": processRunning("pCloud.exe"),
		"official_drive_present":  mask&(1<<('P'-'A')) != 0}, nil
}

func processRunning(name string) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), name) {
			return true
		}
	}
	return false
}

func rawCall(args []string) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: pcs-agent call <method> [json-params]")
		return 2
	}
	var params any
	if len(args) == 2 {
		params = json.RawMessage(args[1])
	}
	return callAgent(args[0], params)
}

// loginState tracks one interactive sign-in at a time.
type loginState struct {
	mu      sync.Mutex
	session *login.Session
	state   string // idle, waiting, done, failed
	err     string
}

func (l *loginState) start(cfg settings, rec journalRecorder, restart func()) (any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.session != nil && !l.session.Done() {
		return map[string]string{"url": l.session.URL}, nil
	}
	s, err := login.Start(context.Background(), cfg.Rclone)
	if err != nil {
		return nil, err
	}
	l.session, l.state, l.err = s, "waiting", ""
	rec.Record("login-started", "", "")
	go func() {
		kv, err := s.Wait()
		if err == nil {
			var store *creds.Store
			if store, err = credStore(); err == nil {
				if ierr := store.Init(); ierr != nil && !errors.Is(ierr, creds.ErrAlreadyInitialized) {
					err = ierr
				} else {
					err = store.SetRemote(cfg.Remote, kv)
				}
			}
		}
		l.mu.Lock()
		if err != nil {
			l.state, l.err = "failed", err.Error()
			rec.Record("login-failed", "", err.Error())
		} else {
			l.state = "done"
			rec.Record("login-completed", kv["hostname"], "") // never the token
		}
		l.mu.Unlock()
		if err == nil {
			time.Sleep(2 * time.Second) // let the dashboard see "done"
			restart()
		}
	}()
	return map[string]string{"url": s.URL}, nil
}

func (l *loginState) status() (any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	st := l.state
	if st == "" {
		st = "idle"
	}
	return map[string]string{"state": st, "error": l.err}, nil
}

func (l *loginState) cancel() (any, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.session != nil {
		l.session.Cancel()
	}
	return map[string]bool{"ok": true}, nil
}

// logout is explicit only: it deletes the stored login (never done on errors).
func confirmed(raw json.RawMessage) bool {
	var p struct {
		Confirm bool `json:"confirm"`
	}
	json.Unmarshal(raw, &p)
	return p.Confirm
}

func logout(raw json.RawMessage, rec journalRecorder, restart func()) (any, error) {
	var p struct {
		Confirm bool `json:"confirm"`
	}
	json.Unmarshal(raw, &p)
	if !p.Confirm {
		return nil, errors.New("logout must be confirmed")
	}
	store, err := credStore()
	if err != nil {
		return nil, err
	}
	if err := store.Logout(); err != nil {
		return nil, err
	}
	forgetIndex() // the drive's saved index holds the account's file names (ADR-0023)
	rec.Record("logout", "", "stored login deleted by the owner")
	go func() { time.Sleep(300 * time.Millisecond); restart() }()
	return map[string]bool{"ok": true}, nil
}
