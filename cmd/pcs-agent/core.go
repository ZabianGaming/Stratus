package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"pcloudsync/internal/auth"
	"pcloudsync/internal/creds"
	"pcloudsync/internal/health"
	"pcloudsync/internal/install"
	"pcloudsync/internal/ipc"
	"pcloudsync/internal/jobobj"
	"pcloudsync/internal/journal"
	"pcloudsync/internal/rclone"
	"pcloudsync/internal/rcloneconf"
	"pcloudsync/internal/single"
	"pcloudsync/internal/supervisor"
	"pcloudsync/internal/winfs"
)

type journalRecorder struct {
	j   *journal.Journal
	log *fileLog
}

func (r journalRecorder) Record(kind, subject, detail string) {
	if r.j != nil {
		r.j.Append(journal.Event{Time: time.Now(), Kind: kind, Subject: subject, Detail: detail})
	}
	r.log.Record(kind, subject, detail)
}

type coreState struct {
	mu    sync.Mutex
	auth  string
	since time.Time
}

func (s *coreState) setAuth(rec journalRecorder, v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auth != v {
		rec.Record("auth-state", v, s.auth)
		s.auth, s.since = v, time.Now()
	}
}

func core() int {
	release, err := single.Acquire("pcs-core" + suffix())
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 3
	}
	defer release()
	// The core's own job: if the core dies, its workers die with it, so the
	// restarted core never finds orphans holding sync roots or files.
	if _, err := jobobj.JoinNew(); err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent: job object:", err)
		return 1
	}
	if err := os.MkdirAll(home(), 0o700); err != nil {
		return 1
	}
	j, err := journal.Open(filepath.Join(home(), "state.db"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent: journal:", err)
		return 1
	}
	defer j.Close()
	rec := journalRecorder{j: j, log: openLog("agent.log")}
	rec.Record("core-start", "", version)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st := &coreState{}
	go authLoop(ctx, st, rec)
	cfg := loadSettings()
	// An installed version verifies its own files first (ADR-0013). A damaged
	// installation runs no syncs at all: binaries that are not the release
	// (partial update, antivirus quarantine, tampering) never touch data.
	exe, _ := os.Executable()
	damaged := install.VerifyRunning(exe)
	if damaged != nil {
		rec.Record("install-damaged", "", damaged.Error())
		cfg.Roots, cfg.Mounts, cfg.Pairs = nil, nil, nil
	}
	book := openLetterBook(home())
	if damaged == nil {
		// Letters of removed or replaced syncs go before any letter is mapped (ADR-0014).
		removed, failed := book.cleanup(cfg)
		for l, t := range removed {
			rec.Record("letter-removed", l, t)
		}
		for l, err := range failed {
			rec.Record("letter-remove-failed", l, err.Error())
		}
	}
	if damaged == nil {
		finishRemovals(ctx, cfg, rec) // Stop: detach removed folders before any engine starts
	}
	owner := openPauseBook(home())
	if owner.err != nil {
		rec.Record("pause-state-unreadable", "", owner.err.Error())
	}
	sup := supervisor.New(supervisor.DefaultPolicy(), rec)
	roots := startRoots(ctx, cfg, sup, rec, book, owner)
	pm := startPairs(ctx, cfg, roots, rec, book, owner)
	cleaner := startCacheCleaner(ctx, cfg, roots, rec)
	up := newUpdater(rec)
	go up.loop(ctx)

	used := newUsageScanner(cfg)
	go used.loop(ctx)
	statusDoc := func() map[string]any {
		st.mu.Lock()
		out := map[string]any{"pid": os.Getpid(), "version": version, "auth": st.auth,
			"since": st.since.Format(time.RFC3339)}
		auth := st.auth
		st.mu.Unlock()
		rs, ms, ps := roots.status(ctx, cfg), roots.mountStatus(cfg), pm.status()
		for i := range rs {
			rs[i].Used = used.get(rs[i].Local)
		}
		for i := range ps {
			ps[i].Used = used.get(ps[i].Local)
			if free, total, err := winfs.FreeBytes(ps[i].Local); err == nil {
				ps[i].DriveFree, ps[i].DriveTotal = free, total
			}
		}
		out["roots"], out["mounts"], out["pairs"] = rs, ms, ps
		sum := summarize(auth, rs, ms, ps)
		if damaged != nil {
			sum.State = health.Attention
			sum.Reasons = append([]string{"Stratus's program files do not match the release (" + damaged.Error() +
				"). Syncing is stopped; reinstall Stratus. Your files and settings are safe."}, sum.Reasons...)
		}
		out["summary"] = sum
		out["update"] = up.status()
		out["min_free_gb"] = float64(cfg.minFree()) / (1 << 30)
		return out
	}
	restartCode := 0
	restartCore := func() { restartCode = exitRestart; stop() }
	quitCore := func() { restartCode = exitQuit; stop() }
	lg := &loginState{}
	rf := &remoteFolders{}
	tv := newTrashView(rec)
	nd := &netDrive{rr: roots, rec: rec, restart: restartCore}
	ca := &cacheAPI{cleaner: cleaner, nd: nd, rec: rec}
	nd.resumeDeferred()
	sizes := &remoteSizes{}
	acct := newAccountView()
	pipe, err := ipc.AgentPipeName()
	if err != nil {
		return 1
	}
	srv, err := ipc.Listen(pipe+suffix(), map[string]ipc.Handler{
		"status":           func(json.RawMessage) (any, error) { return statusDoc(), nil },
		"conflicts":        func(json.RawMessage) (any, error) { return conflictsList(cfg) },
		"conflict-resolve": func(p json.RawMessage) (any, error) { return conflictResolve(cfg, rec, p) },
		"diagnostics": func(json.RawMessage) (any, error) {
			return diagnostics(func() any { return statusDoc() }, j)
		},
		"inventory":      func(json.RawMessage) (any, error) { return inventory(cfg) },
		"settings-get":   func(json.RawMessage) (any, error) { return settingsGet() },
		"settings-check": func(p json.RawMessage) (any, error) { return settingsCheck(p) },
		"settings-save": func(p json.RawMessage) (any, error) {
			return settingsSave(p, rec, restartCore)
		},
		"login-start":  func(json.RawMessage) (any, error) { return lg.start(cfg, rec, restartCore) },
		"login-status": func(json.RawMessage) (any, error) { return lg.status() },
		"login-cancel": func(json.RawMessage) (any, error) { return lg.cancel() },
		"logout": func(p json.RawMessage) (any, error) {
			if confirmed(p) {
				tv.logout(ctx) // revoke the trash session before the creds directory is cleared
			}
			return logout(p, rec, restartCore)
		},
		"approve-deletes":    func(p json.RawMessage) (any, error) { return roots.approve(ctx, p) },
		"policy-report":      func(p json.RawMessage) (any, error) { return roots.policyReport(p) },
		"pair":               func(p json.RawMessage) (any, error) { return pm.command(p) },
		"journal":            func(json.RawMessage) (any, error) { return j.Recent(100) },
		"remote-folders":     func(p json.RawMessage) (any, error) { return rf.list(ctx, p) },
		"remote-mark":        func(p json.RawMessage) (any, error) { return rf.mark(ctx, p) },
		"remote-mkdir":       func(p json.RawMessage) (any, error) { return rf.mkdir(ctx, p) },
		"remote-size":        func(p json.RawMessage) (any, error) { return rf.size(ctx, sizes, p) },
		"account-usage":      func(json.RawMessage) (any, error) { return rf.accountUsage(ctx, sizes) },
		"account-info":       func(json.RawMessage) (any, error) { return acct.get(ctx) },
		"cache-status":       func(json.RawMessage) (any, error) { return ca.status(ctx) },
		"cache-save":         func(p json.RawMessage) (any, error) { return ca.save(p) },
		"cache-clear":        func(p json.RawMessage) (any, error) { return ca.clear(ctx, p) },
		"trash-list":         func(p json.RawMessage) (any, error) { return tv.list(ctx, p) },
		"trash-login":        func(p json.RawMessage) (any, error) { return tv.login(ctx, p) },
		"trash-logout":       func(json.RawMessage) (any, error) { return tv.logout(ctx) },
		"trash-weblogin":     func(p json.RawMessage) (any, error) { return tv.webLogin(ctx, p) },
		"trash-clear":        func(p json.RawMessage) (any, error) { return tv.clear(ctx, p) },
		"trash-clear-status": func(json.RawMessage) (any, error) { return tv.clearStatus() },
		"trash-clear-cancel": func(json.RawMessage) (any, error) { return tv.cancelClear() },
		"netdrive-status":    func(json.RawMessage) (any, error) { return nd.status(cfg) },
		"drive-search":       func(p json.RawMessage) (any, error) { return nd.search(ctx, cfg, p) },
		"drive-sizes":        func(p json.RawMessage) (any, error) { return nd.sizes(ctx, cfg, p) },
		"drive-duplicates":   func(p json.RawMessage) (any, error) { return nd.duplicates(ctx, cfg, p) },
		"netdrive-enable":    func(p json.RawMessage) (any, error) { return nd.enable(cfg, p) },
		"netdrive-disable":   func(p json.RawMessage) (any, error) { return nd.disable(cfg, p) },
		"netdrive-retry":     func(json.RawMessage) (any, error) { return nd.retry() },
		"update-check": func(json.RawMessage) (any, error) {
			up.check(ctx, true)
			return up.status(), nil
		},
		"update-install": func(p json.RawMessage) (any, error) { return up.install(ctx, p, pm) },
		"sync-pause":     func(p json.RawMessage) (any, error) { return syncPause(p, roots, pm) },
		"quit": func(json.RawMessage) (any, error) {
			rec.Record("quit-requested", "", "")
			go func() { time.Sleep(300 * time.Millisecond); quitCore() }()
			return map[string]bool{"quitting": true}, nil
		},
		"sync-remove": func(p json.RawMessage) (any, error) {
			return syncRemove(ctx, p, roots, owner, rec, restartCore)
		},
	})
	if err != nil {
		rec.Record("ipc-error", "", err.Error())
		return 1
	}
	go func() { <-ctx.Done(); srv.Close() }()
	srv.Serve()
	rec.Record("core-stop", "", fmt.Sprint(restartCode))
	return restartCode
}

// authLoop drives the auth state machine with real probes. It never deletes
// or rewrites the token; the only config change it makes is correcting the
// region hostname after the other region answered successfully.
func authLoop(ctx context.Context, st *coreState, rec journalRecorder) {
	cfg := loadSettings()
	var m *auth.Machine
	for ctx.Err() == nil {
		store, err := credStore()
		var remote map[string]string
		if err == nil {
			remote, err = store.Remote(cfg.Remote)
		}
		if err != nil {
			if errorsIs(err, creds.ErrNotConfigured) || strings.Contains(err.Error(), "not configured") {
				st.setAuth(rec, "unconfigured")
			} else {
				st.setAuth(rec, "credential-error")
				rec.Record("credential-error", "", err.Error())
			}
			m = nil
			if !sleepCtx(ctx, 30*time.Second) {
				return
			}
			continue
		}
		home := remote["hostname"]
		if home == "" {
			home = "api.pcloud.com"
		}
		if m == nil {
			m = auth.New(home, time.Now())
		}
		at, host := m.Next(time.Now())
		if at.IsZero() || !sleepCtx(ctx, time.Until(at)) {
			return
		}
		override := ""
		if host != home {
			override = host
		}
		exe, _ := os.Executable()
		r := rclone.Runner{Bin: cfg.Rclone, Config: store.ConfigPath(), PasswordCommand: []string{exe, "credhelper"}}
		res := r.Probe(ctx, cfg.Remote+":", override)
		if ctx.Err() != nil {
			return
		}
		m.Apply(res, host, time.Now())
		if res.Class != auth.OK {
			rec.Record("auth-probe", host, fmt.Sprintf("%s %d", res.Class, res.Code))
		}
		st.setAuth(rec, string(m.State()))
		if mm := m.RegionMismatch(); mm != "" && mm != home {
			if err := setHostname(store, cfg.Remote, mm); err != nil {
				rec.Record("region-fix-failed", mm, err.Error())
			} else {
				rec.Record("region-fixed", mm, home)
				m = nil
			}
		}
	}
}

func setHostname(s *creds.Store, remote, host string) error {
	plain, err := s.Load()
	if err != nil && !errors.Is(err, creds.ErrRecoveredFromBackup) {
		return err
	}
	secs, err := rcloneconf.Parse(plain)
	if err != nil {
		return err
	}
	if _, ok := secs[remote]; !ok {
		return errors.New("remote missing")
	}
	var out []string
	cur := ""
	done := false
	for _, line := range strings.Split(string(plain), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			if cur == remote && !done {
				out = append(out, "hostname = "+host)
				done = true
			}
			cur = t[1 : len(t)-1]
		}
		if k, _, ok := strings.Cut(t, "="); ok && cur == remote && strings.TrimSpace(k) == "hostname" {
			line, done = "hostname = "+host, true
		}
		out = append(out, line)
	}
	if !done {
		out = append(out, "hostname = "+host)
	}
	return s.Save([]byte(strings.Join(out, "\n")))
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func statusCmd() int { return callAgent("status", nil) }

// callAgent sends one IPC request and prints the JSON result.
func callAgent(method string, params any) int {
	pipe, err := ipc.AgentPipeName()
	if err != nil {
		return 1
	}
	var out any
	if err := ipc.Call(context.Background(), pipe+suffix(), method, params, &out); err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
	return 0
}
