package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pcloudsync/internal/drive"
	"pcloudsync/internal/lease"
	"pcloudsync/internal/pairs"
	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/policy"
	"pcloudsync/internal/watch"
	"pcloudsync/internal/winfs"
)

// pairManager schedules folder pairs (and the full mirror, which is a
// two-way pair on the whole account). Runs are triggered by the interval,
// by the folder watcher (debounced) or by the owner.
// A pair that has never synced starts its first sync by itself when the
// preview shows nothing to decide (ADR-0015); otherwise needs-init and
// deletes-held never auto-run: they wait for an owner command.
type pairManager struct {
	rec    journalRecorder
	mu     sync.Mutex
	state  map[string]*pairState
	kicks  map[string]chan pairs.Op
	paused bool       // an update is draining: no new runs start
	owner  *pauseBook // syncs the owner paused (ADR-0014)

	minFree   uint64        // free space a downloading pair keeps on its drive (ADR-0016)
	spaceTick time.Duration // how often a running download re-checks free space
	// freeBytes reads a drive's free space; nil = winfs.FreeBytes. Tests set it
	// before the loop starts (a field, not a global, so no test races a loop
	// still running after it ends).
	freeBytes func(string) (free, total uint64, err error)
}

// lowSpace reports whether local's drive is below the low-space limit.
func (m *pairManager) lowSpace(local string) (bool, uint64) {
	read := m.freeBytes
	if read == nil {
		read = winfs.FreeBytes
	}
	free, _, err := read(local)
	if err != nil {
		return false, 0 // unknown: the run itself fails cleanly on a full disk
	}
	return free < m.minFree, free
}

func lowSpaceDetail(free, min uint64) string {
	return fmt.Sprintf("the drive has %.1f GB free; syncing resumes by itself when at least %.0f GB are free",
		float64(free)/(1<<30), float64(min)/(1<<30))
}

// pause stops new runs from starting (running ones finish); used before an update.
func (m *pairManager) pause(p bool) {
	m.mu.Lock()
	m.paused = p
	m.mu.Unlock()
}

// running reports whether any pair is in the middle of a run.
func (m *pairManager) running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.state {
		if s.State == "running" {
			return true
		}
	}
	return false
}

type pairState struct {
	Name        string               `json:"name"`
	Local       string               `json:"local"`
	Remote      string               `json:"remote"`
	Mode        pairs.Mode           `json:"mode"`
	State       string               `json:"state"`
	LastOutcome pairs.Outcome        `json:"last_outcome,omitempty"`
	LastDetail  string               `json:"last_detail,omitempty"`
	LastRun     time.Time            `json:"last_run,omitempty"`
	NextRun     time.Time            `json:"next_run,omitempty"`
	Preview     *pairs.PreviewReport `json:"preview,omitempty"`
	Error       string               `json:"error,omitempty"`
	Paused      bool                 `json:"paused,omitempty"`
	PausedSince time.Time            `json:"paused_since,omitempty"`
	Used        *diskUse             `json:"used,omitempty"`        // space the folder takes on this PC
	DriveFree   uint64               `json:"drive_free,omitempty"`  // free space on its drive
	DriveTotal  uint64               `json:"drive_total,omitempty"` // size of its drive
}

func (m *pairManager) set(name string, f func(*pairState)) {
	m.mu.Lock()
	f(m.state[name])
	m.mu.Unlock()
}

// leaser builds the account lease from the stored pCloud token. It is nil
// unless the owner configured lease_root_id (creating /.pcs in production
// needs explicit approval, ADR-0008).
func buildLeaser(cfg settings) (pairs.Leaser, error) {
	if cfg.LeaseRootID == nil {
		return nil, errors.New("lease_root_id not configured")
	}
	name := cfg.LeaseRemote
	if name == "" {
		name = cfg.Remote
	}
	api, err := apiClient(cfg, name)
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	return pairs.ManagerLeaser{M: &lease.Manager{API: api, Root: *cfg.LeaseRootID, Device: host}}, nil
}

// apiClient builds the direct pCloud client from the stored token of remote
// name. The token stays in the client's Authorization header.
func apiClient(cfg settings, name string) (*pcloudapi.Client, error) {
	base, token, err := apiBase(cfg, name)
	if err != nil {
		return nil, err
	}
	return pcloudapi.New(base, token), nil
}

// apiBase returns the API host of remote name (api or eapi, by account
// region) and its OAuth token.
func apiBase(cfg settings, name string) (base, token string, err error) {
	store, err := credStore()
	if err != nil {
		return "", "", err
	}
	sec, err := store.Remote(name)
	if err != nil {
		return "", "", err
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(sec["token"]), &tok); err != nil || tok.AccessToken == "" {
		return "", "", fmt.Errorf("remote %q has no pCloud token", name)
	}
	base = cfg.LeaseAPIURL
	if base != "" && !strings.HasPrefix(base, "https://") && !strings.HasPrefix(base, "http://127.0.0.1:") {
		return "", "", fmt.Errorf("lease_api_url must be https (or loopback for tests)")
	}
	if base == "" {
		host := sec["hostname"]
		if host == "" {
			host = "api.pcloud.com"
		}
		base = "https://" + host
	}
	return base, tok.AccessToken, nil
}

func startPairs(ctx context.Context, cfg settings, rr *rootRunner, rec journalRecorder, book *letterBook, owner *pauseBook) *pairManager {
	m := &pairManager{rec: rec, state: map[string]*pairState{}, kicks: map[string]chan pairs.Op{}, owner: owner,
		minFree: cfg.minFree(), spaceTick: 30 * time.Second}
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
	errs := pairs.Validate(cfg.Pairs, scopes)
	leaser, lerr := buildLeaser(cfg)
	store, serr := credStore()
	exe, _ := os.Executable()
	for _, p := range cfg.Pairs {
		st := &pairState{Name: p.Name, Local: p.Local, Remote: p.Remote, Mode: p.Mode, State: "idle"}
		m.state[p.Name] = st
		switch {
		case errs[p.Name] != "":
			st.State, st.Error = "refused", errs[p.Name]
		case serr != nil:
			st.State, st.Error = "refused", "credentials: "+serr.Error()
		case lerr != nil && p.Mode != pairs.Download && !p.SingleWriter:
			st.State, st.Error = "refused", "cross-device lease unavailable: "+lerr.Error()
		}
		if st.State == "refused" {
			rec.Record("pair-refused", p.Name, st.Error)
			continue
		}
		if p.Letter != "" {
			l := strings.ToUpper(p.Letter)
			used := l == "P" || l == "C"
			for _, r := range cfg.Roots {
				used = used || strings.EqualFold(r.Letter, l)
			}
			for _, mt := range cfg.Mounts {
				used = used || strings.EqualFold(mt.Letter, l)
			}
			if used {
				st.Error = "drive letter " + l + " is reserved or used by another root"
			} else if err := os.MkdirAll(p.Local, 0o755); err != nil {
				st.Error = err.Error()
			} else if err := drive.Ensure(l, p.Local); err != nil {
				st.Error = "drive letter: " + err.Error()
			} else {
				book.add(l, p.Local)
			}
			if st.Error != "" {
				rec.Record("pair-letter-failed", p.Name, st.Error)
			}
		}
		r := &pairs.Runner{Pair: p, Rclone: cfg.Rclone, Config: store.ConfigPath(),
			PasswordCommand: []string{exe, "credhelper"}, WorkDir: filepath.Join(home(), "bisync", p.Name),
			LogDir: filepath.Join(home(), "logs"), LinkDir: filepath.Join(home(), "links"), Lease: leaser, Log: rec}
		kick := make(chan pairs.Op, 4)
		m.kicks[p.Name] = kick
		go m.loop(ctx, r, kick)
	}
	return m
}

func (m *pairManager) loop(ctx context.Context, r *pairs.Runner, kick chan pairs.Op) {
	interval := r.Interval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	var events <-chan struct{}
	backoff := time.Duration(0)
	timer := time.NewTimer(2 * time.Second) // first scheduled run shortly after start
	defer timer.Stop()
	var debounce <-chan time.Time
	for {
		if events == nil {
			if ch, err := watch.Watch(ctx, r.Local); err == nil {
				events = ch
			}
		}
		op := pairs.Run
		select {
		case <-ctx.Done():
			return
		case _, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			// Our own writes during a run also arrive here; they cause at most one
			// extra no-op run, which is cheaper than missing a user's change.
			debounce = time.After(5 * time.Second)
			continue
		case <-debounce:
			debounce = nil
		case <-timer.C:
		case op = <-kick:
		}
		m.mu.Lock()
		cur, paused := m.state[r.Name].State, m.paused
		m.mu.Unlock()
		if paused {
			timer.Reset(time.Minute)
			continue // an update is about to restart the agent
		}
		if m.owner.paused("pair", r.Name) && op != pairs.Preview {
			timer.Reset(interval)
			continue // paused by the owner; Resume queues a run
		}
		if op == pairs.Run && (cur == string(pairs.NeedsInit) || cur == "attention") {
			timer.Reset(interval)
			continue // waits for the owner
		}
		if op != pairs.Preview && r.WritesLocal() {
			if low, free := m.lowSpace(r.Local); low {
				if cur != "low-space" {
					m.rec.Record("pair-low-space", r.Name, lowSpaceDetail(free, m.minFree))
				}
				m.set(r.Name, func(s *pairState) { s.State, s.LastDetail = "low-space", lowSpaceDetail(free, m.minFree) })
				timer.Reset(time.Minute)
				continue
			}
		}
		m.set(r.Name, func(s *pairState) { s.State = "running" })
		runCtx, stopRun := context.WithCancel(ctx)
		var ranOut atomic.Uint64 // free bytes when a download was stopped for space
		if r.WritesLocal() {
			go m.watchSpace(runCtx, r.Local, stopRun, &ranOut)
		}
		res := r.Execute(runCtx, op)
		if op == pairs.Run && res.Outcome == pairs.NeedsInit && res.FirstSync && runCtx.Err() == nil {
			m.set(r.Name, func(s *pairState) { s.LastDetail = "first sync: comparing both sides" })
			res = r.FirstSync(runCtx)
		}
		stopRun()
		if free := ranOut.Load(); free > 0 && ctx.Err() == nil {
			// Stopped mid-run: bisync recovers on the next run (--recover).
			m.rec.Record("pair-low-space", r.Name, "run stopped: "+lowSpaceDetail(free-1, m.minFree))
			m.set(r.Name, func(s *pairState) {
				s.State, s.LastOutcome, s.LastDetail, s.LastRun = "low-space", pairs.Failed, lowSpaceDetail(free-1, m.minFree), time.Now()
			})
			timer.Reset(time.Minute)
			continue
		}
		next := interval
		switch res.Outcome {
		case pairs.Failed, pairs.LeaseBusy, pairs.LeaseLost, pairs.RootMissing:
			if backoff == 0 {
				backoff = 30 * time.Second
			} else if backoff *= 2; backoff > interval {
				backoff = interval
			}
			next = backoff
		default:
			backoff = 0
		}
		m.set(r.Name, func(s *pairState) {
			s.LastOutcome, s.LastDetail, s.LastRun, s.NextRun = res.Outcome, res.Detail, time.Now(), time.Now().Add(next)
			if res.Preview != nil {
				s.Preview = res.Preview
			}
			switch {
			case op == pairs.Preview && res.Outcome == pairs.OK:
				s.State = string(pairs.NeedsInit) // still waiting for init
			case res.Outcome == pairs.OK:
				s.State = "idle"
			case res.Outcome == pairs.DeletesHeld:
				s.State = "attention"
			default:
				s.State = string(res.Outcome)
			}
		})
		timer.Reset(next)
	}
}

// watchSpace stops a downloading run when its drive falls below the limit.
func (m *pairManager) watchSpace(ctx context.Context, local string, stop context.CancelFunc, ranOut *atomic.Uint64) {
	t := time.NewTicker(m.spaceTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if low, free := m.lowSpace(local); low {
				ranOut.Store(free + 1) // +1: zero means "not stopped"
				stop()
				return
			}
		}
	}
}

func (m *pairManager) status() []pairState {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []pairState
	for _, s := range m.state {
		c := *s
		c.PausedSince = m.owner.since("pair", s.Name)
		c.Paused = !c.PausedSince.IsZero()
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (m *pairManager) command(raw json.RawMessage) (any, error) {
	var p struct {
		Name string   `json:"name"`
		Op   pairs.Op `json:"op"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	switch p.Op {
	case pairs.Run, pairs.Preview, pairs.Init, pairs.Approve:
	default:
		return nil, fmt.Errorf("unknown pair operation %q", p.Op)
	}
	kick, ok := m.kicks[p.Name]
	if !ok {
		return nil, fmt.Errorf("pair %q is not running (see status)", p.Name)
	}
	if p.Op != pairs.Preview && m.owner.paused("pair", p.Name) {
		return nil, fmt.Errorf("%q is paused; resume it first", p.Name)
	}
	select {
	case kick <- p.Op:
	default:
		return nil, errors.New("pair is busy; try again")
	}
	m.rec.Record("pair-command", p.Name, string(p.Op))
	return map[string]string{"queued": string(p.Op)}, nil
}

// setPaused pauses or resumes one pair. Resume queues a run at once, so
// changes made while paused sync without waiting for the schedule.
func (m *pairManager) setPaused(name string, paused bool) error {
	m.mu.Lock()
	_, ok := m.state[name]
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("unknown folder pair %q", name)
	}
	changed, err := m.owner.set("pair", name, paused, time.Now())
	if err != nil || !changed {
		return err
	}
	if paused {
		m.rec.Record("sync-paused", name, "pair")
		return nil
	}
	m.rec.Record("sync-resumed", name, "pair")
	if kick, ok := m.kicks[name]; ok {
		select {
		case kick <- pairs.Run:
		default: // a run is already queued
		}
	}
	return nil
}

func pairCmd(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: pcs-agent pair <name> preview|init|approve|run")
		return 2
	}
	return callAgent("pair", map[string]string{"name": args[0], "op": strings.ToLower(args[1])})
}
