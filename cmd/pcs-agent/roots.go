package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/cfroot"
	"pcloudsync/internal/drive"
	"pcloudsync/internal/mount"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
	"pcloudsync/internal/policy"
	"pcloudsync/internal/supervisor"
	"pcloudsync/internal/winfs"
)

// rootRunner owns the hybrid/on-demand roots of this device: validation,
// drive letters, one supervised engine per root, status and approvals.
type rootRunner struct {
	sup     *supervisor.Supervisor
	rec     journalRecorder
	mu      sync.Mutex
	workers map[string]*ondemand.Worker
	errs    map[string]string
	letters map[string]string
	mounts  map[string]*mount.Worker
	mErrs   map[string]string
	mHeld   map[string]string   // network drives held (ADR-0019): name -> reason
	mStart  func(m mount.Mount) // starts one mount (set by startMounts)
	mCfg    map[string]mount.Mount
	// mCacheHold is why the network drive's cache location blocks it ("" = none).
	mCacheHold func() string
	mStartHook func(m mount.Mount) // tests: replaces starting the mount process
	owner      *pauseBook          // roots the owner paused (ADR-0014)
	mFellBack  bool                // a drive already fell back to the official rclone
	names      map[string]bool     // configured roots
}

func specName(root string) string { return "ondemand-" + root }

// validateRoots rejects roots that would overlap each other (ADR-0004), use a
// drive root, sit inside another provider's sync root, or reuse a letter.
func validateRoots(roots []ondemand.Root) map[string]string {
	errs := map[string]string{}
	norm := func(p string) string { return strings.ToLower(filepath.Clean(p)) + `\` }
	letters := map[string]string{}
	for i, r := range roots {
		switch {
		case r.Name == "" || strings.ContainsAny(r.Name, `\/:*?"<>| `):
			errs[r.Name] = "invalid root name"
			continue
		case r.Remote == "":
			errs[r.Name] = "no remote configured"
			continue
		}
		if err := policy.Validate(r.Policies); err != nil {
			errs[r.Name] = err.Error()
			continue
		}
		if err := cfroot.CheckCandidate(r.Local); err != nil {
			errs[r.Name] = err.Error()
			continue
		}
		for j, o := range roots {
			switch {
			case i == j:
			case strings.EqualFold(r.Name, o.Name):
				errs[r.Name] = "another Cloud Files folder has the same name"
			case strings.HasPrefix(norm(r.Local), norm(o.Local)) || strings.HasPrefix(norm(o.Local), norm(r.Local)):
				errs[r.Name] = fmt.Sprintf("overlaps root %q", o.Name)
			case o.Remote != "" && pairs.RemoteOverlaps(r.Remote, o.Remote):
				// One engine per pCloud folder (ADR-0004, ADR-0014).
				errs[r.Name] = fmt.Sprintf("its pCloud folder overlaps root %q", o.Name)
			}
		}
		if r.Letter != "" {
			if strings.EqualFold(r.Letter, "P") {
				errs[r.Name] = "drive letter P is reserved for the official pCloud client"
			} else if other, dup := letters[strings.ToUpper(r.Letter)]; dup {
				errs[r.Name] = fmt.Sprintf("drive letter %s already used by root %q", r.Letter, other)
			}
			letters[strings.ToUpper(r.Letter)] = r.Name
		}
	}
	return errs
}

func startRoots(ctx context.Context, cfg settings, sup *supervisor.Supervisor, rec journalRecorder, book *letterBook, owner *pauseBook) *rootRunner {
	rr := &rootRunner{sup: sup, rec: rec, workers: map[string]*ondemand.Worker{}, errs: validateRoots(cfg.Roots),
		letters: map[string]string{}, mounts: map[string]*mount.Worker{}, mErrs: map[string]string{}, owner: owner,
		names: map[string]bool{}, mHeld: map[string]string{}, mCfg: map[string]mount.Mount{}}
	for _, r := range cfg.Roots {
		rr.names[r.Name] = true
	}
	store, err := credStore()
	if err != nil {
		for _, r := range cfg.Roots {
			rr.errs[r.Name] = "credentials: " + err.Error()
		}
		return rr
	}
	exe, _ := os.Executable()
	// With the cross-device lease configured, every engine holds its cloud writes
	// until this device holds the lease (fork P-08), like folder pairs do.
	leaser, lerr := buildLeaser(cfg)
	if lerr != nil && len(cfg.Roots) > 0 {
		rec.Record("root-gate-off", "", "cloud writes are not coordinated with other PCs: "+lerr.Error())
	}
	// Every root runs with the write gate so Pause can hold its changes; without
	// the lease, the gate opens whenever writes wait and the root is not paused.
	acquire := ondemand.NoLease
	if leaser != nil {
		acquire = func(ctx context.Context) (ondemand.Held, error) { return leaser.Acquire(ctx, pairs.LeaseTree) }
	}
	for _, r := range cfg.Roots {
		if msg, bad := rr.errs[r.Name]; bad {
			rec.Record("root-refused", r.Name, msg)
			continue
		}
		if err := os.MkdirAll(r.Local, 0o755); err != nil {
			rr.errs[r.Name] = err.Error()
			continue
		}
		w := &ondemand.Worker{Root: r, Bin: cfg.Engine, Config: store.ConfigPath(),
			StateDir: filepath.Join(home(), "engines", r.Name), LogDir: filepath.Join(home(), "logs"),
			PasswordCommand: []string{exe, "credhelper"}, WriteGate: true}
		rr.workers[r.Name] = w
		if r.Letter != "" {
			letter := strings.ToUpper(r.Letter)
			if err := drive.Ensure(letter, r.Local); err != nil {
				rec.Record("letter-failed", r.Name, err.Error())
				rr.errs[r.Name] = "drive letter: " + err.Error()
			} else {
				rr.letters[r.Name] = letter
				book.add(letter, r.Local)
			}
		}
		go sup.Run(ctx, supervisor.Spec{Name: specName(r.Name), Command: w.Command, Health: w.Health})
		name := r.Name
		g := &ondemand.GateController{T: w, Acquire: acquire,
			Paused: func() bool { return owner.paused("root", name) },
			Log:    func(kind, detail string) { rec.Record(kind, name, detail) }}
		go g.Run(ctx)
		rec.Record("root-start", r.Name, r.Local)
		if len(r.Policies) > 0 {
			go rr.applyPolicies(ctx, w)
		}
	}
	rr.startMounts(ctx, cfg, store.ConfigPath(), exe)
	return rr
}

// mountBin is the program drives run on: the fork build (pcs-rclone), whose
// mount gives files the same IDs at every start (fork P-12, ADR-0023). If it
// is missing, the official rclone, with say true the first time only.
func (rr *rootRunner) mountBin(cfg settings) (bin string, say bool) {
	if cfg.Engine != "" {
		if st, err := os.Stat(cfg.Engine); err == nil && !st.IsDir() {
			return cfg.Engine, false
		}
	}
	rr.mu.Lock()
	defer rr.mu.Unlock()
	say, rr.mFellBack = !rr.mFellBack, true
	return cfg.Rclone, say
}

// drivePrefetchFiles is how many photos and videos per listed folder the
// drive prefetches the start and end of (fork P-13, ADR-0023): about 1 MB
// each with the read-ahead, so at most about 300 MB per folder.
const drivePrefetchFiles = 300

// drivePrefetch is the --prefetch-media value for a drive running on bin:
// only the fork's mount has it.
func drivePrefetch(cfg settings, bin string) int {
	if cfg.Engine != "" && bin == cfg.Engine {
		return drivePrefetchFiles
	}
	return 0
}

// driveIndexPath is the saved index file of a drive running on bin (fork
// P-14, ADR-0023): only the network drive on the fork's engine has one.
func driveIndexPath(cfg settings, bin, name string) string {
	if name == netDriveName && cfg.Engine != "" && bin == cfg.Engine && !accountDataStale() {
		return filepath.Join(indexDir(), name+".db")
	}
	return ""
}

func indexDir() string { return filepath.Join(home(), "index") }

// driveHeaderMB is the header store's size (fork P-15): about 128 KB per photo,
// so 4 GB holds the details of about 32,000 photos, newest used first.
const driveHeaderMB = 4096

// driveHeaderStore is the header store's folder (beside the drive's cache
// folder cacheDir), size and background fill (fork P-15, P-16) for a drive
// running on bin: only the network drive on the fork's engine has one.
func driveHeaderStore(cfg settings, bin, name, cacheDir string) (dir, max string, fill bool) {
	if name != netDriveName || cfg.Engine == "" || bin != cfg.Engine || accountDataStale() {
		return "", "", false
	}
	return filepath.Join(filepath.Dir(cacheDir), name+"-headers"), fmt.Sprintf("%dM", cfg.headerLimitMB()), cfg.headerFill()
}

// headersDir is the network drive's header store folder, beside its cache.
func headersDir(cfg settings) string {
	return filepath.Join(filepath.Dir(netDriveCacheDir(cfg, netDriveName)), netDriveName+"-headers")
}

// forgetIndex deletes what the drive keeps of the signed-out account: the saved
// index (its file names) and the header store (the starts and ends of its
// photos). A drive still holding them leaves a marker: until clearStaleIndex
// deletes them at a start, the drive uses neither (review I5).
func forgetIndex() {
	e1, e2 := os.RemoveAll(indexDir()), os.RemoveAll(headersDir(loadSettings()))
	if e1 != nil || e2 != nil {
		_ = os.WriteFile(indexDir()+".stale", nil, 0o600)
	}
}

func accountDataStale() bool {
	_, err := os.Stat(indexDir() + ".stale")
	return err == nil
}

func clearStaleIndex() {
	if !accountDataStale() {
		return
	}
	e1, e2 := os.RemoveAll(indexDir()), os.RemoveAll(headersDir(loadSettings()))
	if e1 == nil && e2 == nil {
		_ = os.Remove(indexDir() + ".stale")
	}
}

// startMounts runs the optional cloud-only drives. A mount letter must be
// free and not used by a root; A–C are never taken. The network drive
// (ADR-0019) is also held while the official pCloud app runs or another
// pCloud drive is mounted, and decides only after the boot grace period.
func (rr *rootRunner) startMounts(ctx context.Context, cfg settings, conf, exe string) {
	clearStaleIndex()
	used := map[string]bool{}
	for _, r := range cfg.Roots {
		used[strings.ToUpper(r.Letter)] = true
	}
	rr.mCacheHold = func() string { return netDriveCacheHold(cfg) }
	rr.mStart = func(m mount.Mount) {
		if rr.mStartHook != nil {
			rr.mStartHook(m)
			rr.mu.Lock()
			delete(rr.mHeld, m.Name)
			rr.mu.Unlock()
			return
		}
		l := strings.ToUpper(m.Letter)
		dir := filepath.Join(home(), "vfs", m.Name)
		if m.Name == netDriveName { // cache size and folder from the cache settings (ADR-0022)
			dir, m.CacheMaxSize = netDriveCacheDir(cfg, m.Name), netDriveMountSize(cfg)
			if md := applyCacheMarkers(m.Name, dir); md != dir {
				rr.rec.Record("cache-move-waiting", m.Name, "files written to the drive upload from the old cache folder first; the move completes after that")
				dir = md
			}
		}
		bin, say := rr.mountBin(cfg)
		if say {
			rr.rec.Record("mount-engine-fallback", m.Name, "the Stratus engine is missing; the drive runs on the official rclone, so files get new IDs at each start and folders open slower")
		}
		w := &mount.Worker{Mount: m, Bin: bin, Config: conf, CacheDir: dir,
			LogDir: filepath.Join(home(), "logs"), PasswordCommand: []string{exe, "credhelper"},
			VolumeSerial: driveVolumeSerial(agentpath.IdentityHome(), m.Name), Prefetch: drivePrefetch(cfg, bin),
			IndexPath:    driveIndexPath(cfg, bin, m.Name),
			MinFreeSpace: fmt.Sprintf("%dM", cfg.minFree()>>20)}
		w.HeaderCacheDir, w.HeaderCacheMax, w.HeaderFill = driveHeaderStore(cfg, bin, m.Name, netDriveCacheDir(cfg, m.Name))
		rr.mu.Lock()
		rr.mounts[m.Name] = w
		delete(rr.mHeld, m.Name)
		rr.mu.Unlock()
		go rr.sup.Run(ctx, supervisor.Spec{Name: "mount-" + m.Name, Command: w.Command, Health: w.Health})
		rr.rec.Record("mount-start", m.Name, l)
	}
	for _, m := range cfg.Mounts {
		err := m.Validate()
		l := strings.ToUpper(m.Letter)
		if err == nil && used[l] {
			err = fmt.Errorf("drive letter %s already used", l)
		}
		if err != nil {
			rr.mErrs[m.Name] = err.Error()
			rr.rec.Record("mount-refused", m.Name, err.Error())
			continue
		}
		used[l] = true
		rr.mCfg[m.Name] = m
		if m.Name == netDriveName {
			m := m
			decide := func() {
				why := netDriveCacheHold(cfg)
				if why == "" {
					why = netDriveHold(l, false)
				}
				if why != "" {
					rr.mu.Lock()
					rr.mHeld[m.Name] = why
					rr.mu.Unlock()
					rr.rec.Record("mount-held", m.Name, why)
					return
				}
				rr.mStart(m)
			}
			if wait := netDriveBootGrace - sinceBoot(); wait > 0 {
				rr.mu.Lock()
				rr.mHeld[m.Name] = "waiting"
				rr.mu.Unlock()
				go func() {
					select {
					case <-ctx.Done():
					case <-time.After(wait):
						decide()
					}
				}()
				continue
			}
			decide()
			continue
		}
		if _, serr := os.Stat(l + `:\`); serr == nil {
			rr.mErrs[m.Name] = fmt.Sprintf("drive letter %s is in use", l)
			rr.rec.Record("mount-refused", m.Name, rr.mErrs[m.Name])
			continue
		}
		rr.mStart(m)
	}
}

// retryMount starts a held network drive when nothing holds it any more;
// otherwise it returns the reason.
func (rr *rootRunner) retryMount(name string) string {
	rr.mu.Lock()
	why, held := rr.mHeld[name]
	m, ok := rr.mCfg[name]
	start := rr.mStart
	rr.mu.Unlock()
	switch {
	case !ok:
		return "the network drive is not on"
	case !held:
		return "" // already running
	case why == "waiting":
		return "Stratus waits a few minutes after Windows starts, so the pCloud app can start first; it decides by itself shortly."
	}
	if rr.mCacheHold != nil {
		why = rr.mCacheHold()
	} else {
		why = ""
	}
	if why == "" {
		why = netDriveHold(m.Letter, false)
	}
	if why != "" {
		rr.mu.Lock()
		rr.mHeld[name] = why
		rr.mu.Unlock()
		return why
	}
	start(m)
	return ""
}

func (rr *rootRunner) mountWorker(name string) *mount.Worker {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.mounts[name]
}

type mountStatus struct {
	Name    string `json:"name"`
	Letter  string `json:"letter"`
	State   string `json:"state"` // running, starting, ..., held, waiting, refused
	PID     int    `json:"pid,omitempty"`
	Error   string `json:"error,omitempty"`
	Held    string `json:"held,omitempty"`    // why the network drive is not mounted
	Warning string `json:"warning,omitempty"` // another pCloud drive appeared while mounted
}

// mountState is a drive's state as the owner sees it: its process can run for a
// while before Windows shows the letter, and only then is it mounted.
func mountState(ws supervisor.Status, letter string) string {
	if ws.State == "" || ws.State == supervisor.Running && !letterInUse(letter) {
		return "starting"
	}
	return string(ws.State)
}

func (rr *rootRunner) mountStatus(cfg settings) []mountStatus {
	sup := rr.sup.Status()
	var out []mountStatus
	for _, m := range cfg.Mounts {
		rr.mu.Lock()
		s := mountStatus{Name: m.Name, Letter: strings.ToUpper(m.Letter), Error: rr.mErrs[m.Name], State: "refused"}
		_, running := rr.mounts[m.Name]
		why, held := rr.mHeld[m.Name]
		rr.mu.Unlock()
		switch {
		case running:
			ws := sup["mount-"+m.Name]
			s.State, s.PID = mountState(ws, m.Letter), ws.PID
			if m.Name == netDriveName {
				s.Warning = netDriveWarning()
			}
		case held && why == "waiting":
			s.State = "waiting"
		case held:
			s.State, s.Held = "held", why
		}
		out = append(out, s)
	}
	return out
}

type rootStatus struct {
	Name           string                   `json:"name"`
	Local          string                   `json:"local"`
	Remote         string                   `json:"remote"`
	Mode           string                   `json:"mode"` // "hybrid" (has folder policies) or "on-demand"
	Letter         string                   `json:"letter,omitempty"`
	State          string                   `json:"state"`
	PID            int                      `json:"pid,omitempty"`
	Restarts       int                      `json:"restarts,omitempty"`
	Error          string                   `json:"error,omitempty"`
	Phase          string                   `json:"phase,omitempty"`
	TrackedFiles   int                      `json:"tracked_files"`
	PendingCount   int                      `json:"pending_count"`
	LastSync       time.Time                `json:"last_sync,omitempty"`
	DeletesBlocked *ondemand.DeletesBlocked `json:"deletes_blocked,omitempty"`
	WriteGate      string                   `json:"write_gate,omitempty"`
	WritesWaiting  int                      `json:"writes_waiting,omitempty"`
	Paused         bool                     `json:"paused,omitempty"`
	PausedSince    time.Time                `json:"paused_since,omitempty"`
	Used           *diskUse                 `json:"used,omitempty"` // downloaded files on this PC
	DriveFree      uint64                   `json:"drive_free,omitempty"`
	DriveTotal     uint64                   `json:"drive_total,omitempty"`
	LowSpace       bool                     `json:"low_space,omitempty"` // below min_free_gb: opening files may fail
}

func (rr *rootRunner) status(ctx context.Context, cfg settings) []rootStatus {
	sup := rr.sup.Status()
	var out []rootStatus
	for _, r := range cfg.Roots {
		rr.mu.Lock()
		s := rootStatus{Name: r.Name, Local: r.Local, Remote: r.Remote, Mode: "on-demand", Letter: rr.letters[r.Name], Error: rr.errs[r.Name]}
		if len(r.Policies) > 0 {
			s.Mode = "hybrid"
		}
		rr.mu.Unlock()
		if free, total, err := winfs.FreeBytes(r.Local); err == nil {
			s.DriveFree, s.DriveTotal, s.LowSpace = free, total, free < cfg.minFree()
		}
		s.PausedSince = rr.owner.since("root", r.Name)
		s.Paused = !s.PausedSince.IsZero()
		w, ok := rr.workers[r.Name]
		if !ok {
			s.State = "refused"
			out = append(out, s)
			continue
		}
		ws := sup[specName(r.Name)]
		s.State, s.PID, s.Restarts = string(ws.State), ws.PID, ws.Restarts
		if s.State == "" {
			s.State = "starting"
		}
		if ws.State == supervisor.Running {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			es, err := w.Status(cctx)
			cancel()
			if err != nil {
				s.State = "starting"
			} else {
				s.Phase, s.TrackedFiles, s.PendingCount, s.LastSync, s.DeletesBlocked =
					es.Phase, es.TrackedFiles, es.PendingCount, es.LastSync, es.DeletesBlocked
				s.WriteGate, s.WritesWaiting = es.WriteGate, es.WritesWaiting
				if es.DeletesBlocked != nil {
					s.State = "attention"
				}
			}
		}
		out = append(out, s)
	}
	return out
}

type approveParams struct {
	Root   string `json:"root"`
	Local  int    `json:"local"`
	Remote int    `json:"remote"`
}

func (rr *rootRunner) approve(ctx context.Context, raw json.RawMessage) (any, error) {
	var p approveParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	w, ok := rr.workers[p.Root]
	if !ok {
		return nil, fmt.Errorf("unknown root %q", p.Root)
	}
	if p.Local < 0 || p.Remote < 0 {
		return nil, errors.New("counts must not be negative")
	}
	if err := w.ApproveDeletes(ctx, p.Local, p.Remote); err != nil {
		return nil, err
	}
	rr.rec.Record("deletes-approved", p.Root, fmt.Sprintf("local %d remote %d", p.Local, p.Remote))
	return map[string]bool{"ok": true}, nil
}

func approveCmd(args []string) int {
	if len(args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: pcs-agent approve-deletes <root> <local-count> <remote-count>")
		return 2
	}
	l, err1 := strconv.Atoi(args[1])
	r, err2 := strconv.Atoi(args[2])
	if err1 != nil || err2 != nil {
		return 2
	}
	return callAgent("approve-deletes", approveParams{Root: args[0], Local: l, Remote: r})
}

// applyPolicies waits for the engine to answer, then applies the root's folder
// policies once per agent start (pin states persist on disk; new files under a
// pinned folder are handled by the engine).
func (rr *rootRunner) applyPolicies(ctx context.Context, w *ondemand.Worker) {
	for ctx.Err() == nil {
		if err := w.Health(ctx); err == nil {
			break
		}
		if !sleepCtx(ctx, 2*time.Second) {
			return
		}
	}
	err := policy.Apply(ctx, w.Local, w.Policies, func() uint64 { return policy.FreeBytes(w.Local) })
	rr.mu.Lock()
	if err != nil {
		rr.errs[w.Name] = "policies: " + err.Error()
	}
	rr.mu.Unlock()
	if err != nil {
		rr.rec.Record("policy-failed", w.Name, err.Error())
		return
	}
	rr.rec.Record("policy-applied", w.Name, fmt.Sprint(len(w.Policies)))
}

// setPaused pauses or resumes one Cloud Files folder; the gate controller
// picks it up within one poll.
func (rr *rootRunner) setPaused(name string, paused bool) error {
	if !rr.names[name] {
		return fmt.Errorf("unknown Cloud Files folder %q", name)
	}
	changed, err := rr.owner.set("root", name, paused, time.Now())
	if err == nil && changed {
		rr.rec.Record(map[bool]string{true: "sync-paused", false: "sync-resumed"}[paused], name, "root")
	}
	return err
}

func (rr *rootRunner) policyReport(raw json.RawMessage) (any, error) {
	var p struct {
		Root string `json:"root"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	w, ok := rr.workers[p.Root]
	if !ok {
		return nil, fmt.Errorf("unknown root %q", p.Root)
	}
	return policy.Report(w.Local, w.Policies)
}
