package pairs

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"pcloudsync/internal/logrot"
)

// CheckFile marks a pair folder on both sides. bisync --check-access refuses
// to run unless it is present in both listings, so an empty, replaced or
// unmounted folder never reads as "everything was deleted".
const CheckFile = ".pcs-pair"

// LeaseTree is the account-wide lease: every cloud-writing run on every
// device serializes on it, so overlapping trees (full mirror vs. a pair
// inside it) can never interleave (ADR-0008).
const LeaseTree = "account"

type Op string

const (
	Run     Op = "run"     // scheduled or event-triggered run
	Preview Op = "preview" // read-only comparison before the initial sync
	Init    Op = "init"    // owner-approved initial baseline (bisync --resync)
	Approve Op = "approve" // owner-approved run past a deletion safety abort
)

type Outcome string

const (
	OK          Outcome = "ok"
	NeedsInit   Outcome = "needs-init"   // no baseline: owner must review a preview and run init
	DeletesHeld Outcome = "deletes-held" // safety abort on deletions: owner must approve
	RootMissing Outcome = "root-missing" // a folder or its check file is missing: nothing changed
	LeaseLost   Outcome = "lease-lost"   // another device broke our lease: run cancelled
	LeaseBusy   Outcome = "lease-busy"   // could not get the lease in time: retry later
	Failed      Outcome = "failed"       // transient or unknown error: retry with backoff
)

type PreviewReport struct {
	Same, Differ, OnlyLocal, OnlyRemote, Errors int
}

type Result struct {
	Outcome  Outcome
	Detail   string
	Duration time.Duration
	Preview  *PreviewReport
	// FirstSync: NeedsInit because this pair has never synced on this PC (not
	// because its history is damaged). Only then may the agent start the first
	// sync by itself (ADR-0015).
	FirstSync bool
}

// Leaser and Held abstract internal/lease for tests.
type Leaser interface {
	Acquire(ctx context.Context, tree string) (Held, error)
}

type Held interface {
	Lost() <-chan struct{}
	Release(ctx context.Context) error
}

type Recorder interface {
	Record(kind, subject, detail string)
}

type Runner struct {
	Pair
	Rclone          string
	Config          string
	PasswordCommand []string
	WorkDir         string
	LogDir          string
	Lease           Leaser
	Log             Recorder
	LeaseTimeout    time.Duration // default 10 min
	LinkDir         string        // where short junctions for deep folders live (agent-private)
	TPSLimit        int           // API transactions per second for rclone (default 10)
	now             func() time.Time
}

func (r *Runner) record(kind, detail string) {
	if r.Log != nil {
		r.Log.Record(kind, r.Name, detail)
	}
}

func (r *Runner) maxDeletePct() int {
	if r.MaxDeletePct > 0 {
		return r.MaxDeletePct
	}
	return 20
}

// alias is the short name used for the local side's junction.
func (r *Runner) alias() string {
	var b strings.Builder
	b.WriteString("pcsl")
	for _, c := range strings.ToLower(r.Name) {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		}
	}
	return b.String()
}

func (r *Runner) remoteDir() string {
	return strings.TrimSuffix(r.Remote, "/")
}

func (r *Runner) remoteJoin(rel string) string {
	base := r.remoteDir()
	if strings.HasSuffix(base, ":") {
		return base + rel
	}
	return base + "/" + rel
}

func quote(parts []string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		if strings.ContainsAny(p, " \"") {
			p = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
		}
		out[i] = p
	}
	return strings.Join(out, " ")
}

func (r *Runner) command(ctx context.Context, args ...string) *exec.Cmd {
	tps := r.TPSLimit
	if tps <= 0 {
		tps = 10
	}
	// --tpslimit keeps every run a good pCloud citizen (bursts trigger IP blocks).
	base := []string{"--config", r.Config, "--ask-password=false", "--password-command", quote(r.PasswordCommand),
		"--color", "NEVER", "--tpslimit", strconv.Itoa(tps)}
	cmd := exec.CommandContext(ctx, r.Rclone, append(base, args...)...)
	var env []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "RCLONE_CONFIG_PASS", "RCLONE_PASSWORD_COMMAND", "RCLONE_CONFIG", "RCLONE_PASSWORD_CHANGE":
			continue
		}
		env = append(env, e)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

// Args returns the rclone arguments for op (exported for tests and diagnostics).
func (r *Runner) Args(op Op) []string {
	src := r.localPath()
	// Never sync: partial uploads, the agent's lease/backup area, hybrid-root sentinels.
	filters := []string{"--exclude", "*.partial", "--exclude", "/.pcs/**", "--exclude", "/.pcs-root"}
	switch r.Mode {
	case TwoWay:
		a := []string{"bisync", src, r.remoteDir(), "--workdir", r.WorkDir,
			"--check-access", "--check-filename", CheckFile,
			"--resilient", "--recover", "--max-lock", "2m",
			"--conflict-resolve", "none", "--conflict-loser", "num",
			"--create-empty-src-dirs", "--compare", "size,modtime",
			"--max-delete", strconv.Itoa(r.maxDeletePct())}
		switch op {
		case Init:
			a = append(a, "--resync")
		case Approve:
			a = append(a, "--force")
		}
		return append(a, filters...)
	case Upload:
		return append([]string{"copy", src, r.remoteDir()}, filters...)
	case Backup:
		ts := r.clock().UTC().Format("20060102-150405")
		return append([]string{"copy", src, r.remoteDir(), "--backup-dir", r.remoteJoin(".pcs/backup/" + r.Name + "/" + ts)}, filters...)
	case Mirror:
		a := append([]string{"sync", src, r.remoteDir()}, filters...)
		if op != Approve {
			a = append(a, "--max-delete", "100")
		}
		return a
	case Download:
		return append([]string{"copy", r.remoteDir(), src}, filters...)
	}
	return nil
}

func (r *Runner) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

func classify(out string, err error) (Outcome, string) {
	low := strings.ToLower(out)
	tail := lastLines(out, 3)
	switch {
	case err == nil:
		return OK, ""
	case strings.Contains(low, "being used by another process"), strings.Contains(low, "locked a portion of the file"):
		// A file held open by another program. bisync aborts this run, and the
		// next one recovers from its backup listings (--recover): retry, do not
		// ask the owner for a new init.
		return Failed, "a file is open in another program and could not be read; retrying: " + lockedName(out)
	case strings.Contains(low, "too many deletes"), strings.Contains(low, "max delete limit"),
		strings.Contains(low, "all files were changed"),
		strings.Contains(low, "max-delete"):
		return DeletesHeld, tail
	case strings.Contains(low, "check file check failed"), strings.Contains(low, "directory not found"),
		strings.Contains(low, "empty current path"), strings.Contains(low, "empty prior path"):
		return RootMissing, tail
	case strings.Contains(low, "must run --resync"), strings.Contains(low, "cannot find prior path1 or path2 listings"):
		return NeedsInit, tail
	}
	return Failed, tail
}

// lockedName extracts the path rclone reported as in use.
func lockedName(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(strings.ToLower(line), "being used by another process") {
			if i := strings.Index(line, "ERROR : "); i >= 0 {
				line = line[i+8:]
			}
			if j := strings.Index(line, ": "); j > 0 {
				return strings.TrimSpace(line[:j])
			}
		}
	}
	return "unknown file"
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}

func (r *Runner) writesCloud() bool { return r.Mode != Download }

func (r *Runner) hasBaseline() bool {
	m, _ := filepath.Glob(filepath.Join(r.WorkDir, "*.path1.lst"))
	return len(m) > 0
}

// Execute performs op. It never runs --resync or --force except for the
// explicit Init and Approve operations.
func (r *Runner) Execute(ctx context.Context, op Op) Result {
	start := time.Now()
	res := r.execute(ctx, op)
	res.Duration = time.Since(start)
	r.record("pair-"+string(op), fmt.Sprintf("%s %s (%s)", res.Outcome, res.Detail, res.Duration.Round(time.Millisecond)))
	return res
}

func (r *Runner) execute(ctx context.Context, op Op) Result {
	if err := os.MkdirAll(r.WorkDir, 0o700); err != nil {
		return Result{Outcome: Failed, Detail: err.Error()}
	}
	localOK := false
	if fi, err := os.Stat(r.Local); err == nil && fi.IsDir() {
		localOK = true
	}
	switch {
	case r.Mode == Download && op == Init && !localOK:
		if err := os.MkdirAll(r.Local, 0o755); err != nil {
			return Result{Outcome: Failed, Detail: err.Error()}
		}
	case !localOK:
		return Result{Outcome: RootMissing, Detail: "local folder " + r.Local + " is missing"}
	}
	if op == Preview {
		rep, err := r.preview(ctx)
		if err != nil {
			return Result{Outcome: Failed, Detail: err.Error()}
		}
		return Result{Outcome: OK, Preview: rep}
	}
	if (op == Run || op == Approve) && !r.initialized() {
		return Result{Outcome: NeedsInit, Detail: "not initialized yet: preview, then init", FirstSync: true}
	}
	if (r.Mode == Mirror || r.Mode == Upload || r.Mode == Backup) && op != Init {
		if _, err := os.Stat(filepath.Join(r.Local, CheckFile)); err != nil {
			return Result{Outcome: RootMissing, Detail: "check file missing in local folder; run init"}
		}
	}

	runCtx := ctx
	if r.writesCloud() && !r.SingleWriter {
		if r.Lease == nil {
			return Result{Outcome: Failed, Detail: "no cross-device lease configured for a cloud-writing pair"}
		}
		timeout := r.LeaseTimeout
		if timeout <= 0 {
			timeout = 10 * time.Minute
		}
		actx, cancel := context.WithTimeout(ctx, timeout)
		held, err := r.Lease.Acquire(actx, LeaseTree)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return Result{Outcome: LeaseBusy, Detail: "lease held by another device"}
			}
			return Result{Outcome: Failed, Detail: "lease: " + err.Error()}
		}
		defer held.Release(context.WithoutCancel(ctx))
		var stop context.CancelFunc
		runCtx, stop = context.WithCancel(ctx)
		defer stop()
		go func() {
			select {
			case <-held.Lost():
				stop()
			case <-runCtx.Done():
			}
		}()
		select {
		case <-held.Lost():
			return Result{Outcome: LeaseLost, Detail: "lease lost before the run started"}
		default:
		}
	}

	if op == Init {
		if err := r.prepareInit(runCtx); err != nil {
			return Result{Outcome: Failed, Detail: err.Error()}
		}
	}
	if r.Mode == TwoWay {
		r.clearStaleLocks()
		if op != Init {
			if ok, damaged := r.quarantineDamagedListings(); damaged && !ok {
				return Result{Outcome: NeedsInit, Detail: "sync history on this PC is damaged and has no valid backup: preview, then start the first sync again (nothing is lost)"}
			}
		}
	}
	var out bytes.Buffer
	cmd := r.command(runCtx, r.Args(op)...)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	r.appendLog(op, out.Bytes())
	if runCtx.Err() != nil && ctx.Err() == nil {
		return Result{Outcome: LeaseLost, Detail: "lease lost during the run; run cancelled"}
	}
	o, d := classify(out.String(), err)
	if op == Init && o == OK {
		os.WriteFile(filepath.Join(r.WorkDir, "initialized"), []byte(time.Now().Format(time.RFC3339)), 0o600)
		os.Remove(filepath.Join(r.WorkDir, reviewFile))
	}
	if r.Mode == TwoWay && o == OK {
		r.ensureBackupListings()
	}
	return Result{Outcome: o, Detail: d}
}

// reviewFile holds why the automatic first sync stopped for the owner's
// review. While it exists the agent never tries again by itself (a preview of
// a large library takes hours); the owner's Init removes it.
const reviewFile = "first-sync-review"

// FirstSyncProblem says why a first sync must wait for the owner, or "" when
// the preview shows it can only add files: nothing differs between the two
// sides, nothing failed to compare, and (one-way mirror) nothing in pCloud
// would be deleted.
func FirstSyncProblem(m Mode, p *PreviewReport) string {
	switch {
	case p == nil:
		return "the two sides could not be compared"
	case p.Errors > 0:
		return fmt.Sprintf("%d file(s) could not be compared", p.Errors)
	case p.Differ > 0:
		if m == TwoWay {
			return fmt.Sprintf("%d file(s) exist on both sides with different contents; the first sync would keep both versions", p.Differ)
		}
		return fmt.Sprintf("%d file(s) exist on both sides with different contents; the first sync would replace one version", p.Differ)
	case m == Mirror && p.OnlyRemote > 0:
		return fmt.Sprintf("%d file(s) are only in pCloud; mirroring this PC would delete them there", p.OnlyRemote)
	}
	return ""
}

// FirstSync starts a never-synced pair by itself (ADR-0015): it previews, and
// runs the initial sync only when FirstSyncProblem finds nothing to decide.
// Otherwise it records why and returns NeedsInit with the preview, and the
// pair waits for the owner as before. It never runs for a pair whose history
// is damaged, and never runs --force.
func (r *Runner) FirstSync(ctx context.Context) Result {
	if r.initialized() {
		return r.Execute(ctx, Run)
	}
	if b, err := os.ReadFile(filepath.Join(r.WorkDir, reviewFile)); err == nil {
		return Result{Outcome: NeedsInit, Detail: "first sync needs your review: " + strings.TrimSpace(string(b))}
	}
	prev := r.Execute(ctx, Preview)
	if prev.Outcome != OK {
		return prev
	}
	if why := FirstSyncProblem(r.Mode, prev.Preview); why != "" {
		os.MkdirAll(r.WorkDir, 0o700)
		os.WriteFile(filepath.Join(r.WorkDir, reviewFile), []byte(why), 0o600)
		r.record("pair-first-sync-held", why)
		return Result{Outcome: NeedsInit, Detail: "first sync needs your review: " + why, Preview: prev.Preview}
	}
	r.record("pair-first-sync-auto", fmt.Sprintf("%+v", *prev.Preview))
	res := r.Execute(ctx, Init)
	res.Preview = prev.Preview
	return res
}

// initialized: the owner ran init for this pair on this device (two-way pairs
// also count an existing bisync baseline from before this stamp existed).
func (r *Runner) initialized() bool {
	if _, err := os.Stat(filepath.Join(r.WorkDir, "initialized")); err == nil {
		return true
	}
	return r.Mode == TwoWay && r.hasBaseline()
}

func (r *Runner) appendLog(op Op, b []byte) {
	if r.LogDir == "" {
		return
	}
	head := fmt.Sprintf("=== %s %s\n", time.Now().Format(time.RFC3339), op)
	logrot.Append(filepath.Join(r.LogDir, "pair-"+r.Name+".log"), append([]byte(head), b...))
}

// check runs `rclone check` local vs cloud and returns its combined report.
func (r *Runner) check(ctx context.Context) ([]string, error) {
	report := filepath.Join(r.WorkDir, "check-combined.txt")
	os.Remove(report)
	var out bytes.Buffer
	cmd := r.command(ctx, "check", r.localPath(), r.remoteDir(), "--combined", report,
		"--exclude", "*.partial", "--exclude", "/.pcs/**", "--exclude", "/.pcs-root", "--exclude", CheckFile)
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	b, rerr := os.ReadFile(report)
	if rerr != nil {
		if err != nil {
			return nil, fmt.Errorf("check: %v: %s", err, lastLines(out.String(), 3))
		}
		return nil, rerr
	}
	var lines []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if l := sc.Text(); len(l) > 2 {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

func (r *Runner) preview(ctx context.Context) (*PreviewReport, error) {
	lines, err := r.check(ctx)
	if err != nil {
		return nil, err
	}
	rep := &PreviewReport{}
	for _, l := range lines {
		switch l[0] {
		case '=':
			rep.Same++
		case '*':
			rep.Differ++
		case '+':
			rep.OnlyLocal++
		case '-':
			rep.OnlyRemote++
		case '!':
			rep.Errors++
		}
	}
	return rep, nil
}

// conflictName mirrors the CFAPI engine's naming: "name (conflict local <ts>).ext".
func conflictName(rel, stamp string) string {
	ext := filepath.Ext(rel)
	return strings.TrimSuffix(rel, ext) + " (conflict local " + stamp + ")" + ext
}

// prepareInit makes the initial baseline lossless: every file that differs
// between the two sides keeps its local version as a conflict copy (rclone's
// --resync would otherwise let one side overwrite the other), and the check
// file is created.
func (r *Runner) prepareInit(ctx context.Context) error {
	local := filepath.Join(r.Local, CheckFile)
	if r.Mode == TwoWay {
		// bisync --check-access needs the marker on both sides. A device joining
		// an existing pair adopts the cloud marker (same bytes and mtime); it
		// never rewrites it, which on a small tree makes every other device see
		// "all files were changed" and abort.
		var out bytes.Buffer
		ls := r.command(ctx, "lsf", "--files-only", "--max-depth", "1", "--include", "/"+CheckFile, r.remoteDir())
		ls.Stdout, ls.Stderr = &out, &out
		if err := ls.Run(); err != nil {
			return fmt.Errorf("look for cloud marker: %v: %s", err, lastLines(out.String(), 2))
		}
		var cp *exec.Cmd
		if strings.TrimSpace(out.String()) == CheckFile {
			cp = r.command(ctx, "copyto", r.remoteJoin(CheckFile), local)
		} else {
			if err := writeMarker(local); err != nil {
				return err
			}
			cp = r.command(ctx, "copyto", local, r.remoteJoin(CheckFile))
		}
		out.Reset()
		cp.Stdout, cp.Stderr = &out, &out
		if err := cp.Run(); err != nil {
			return fmt.Errorf("sync pair marker: %v: %s", err, lastLines(out.String(), 2))
		}
	} else if r.Mode == Mirror || r.Mode == Upload || r.Mode == Backup {
		if err := writeMarker(local); err != nil {
			return err
		}
	}
	if r.Mode != TwoWay {
		return nil
	}
	lines, err := r.check(ctx)
	if err != nil {
		return err
	}
	stamp := r.clock().Format("20060102-150405")
	for _, l := range lines {
		if l[0] != '*' {
			continue
		}
		rel := filepath.FromSlash(strings.TrimSpace(l[2:]))
		from := filepath.Join(r.Local, rel)
		to := filepath.Join(r.Local, conflictName(rel, stamp))
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("keep local version of %s: %w", rel, err)
		}
		r.record("pair-conflict-kept", rel)
	}
	return nil
}

// sessionNameLimit keeps bisync's listing file names ("<path1>..<path2>.path1.lst",
// built from both full paths) under the 255-character component limit.
const sessionNameLimit = 200

// localPath is the path rclone sees for the local side. For deep folders it
// is a short directory junction under LinkDir (no admin rights needed); the
// junction is verified to point at Local before every use. Junctions are
// never followed by agent cleanup: removing one removes only the link.
func (r *Runner) localPath() string {
	if r.LinkDir == "" || len(canonicalName(r.Local))+len(canonicalName(r.Remote)) < sessionNameLimit {
		return r.Local
	}
	link := filepath.Join(r.LinkDir, r.alias())
	if target, err := os.Readlink(link); err == nil && strings.EqualFold(filepath.Clean(strings.TrimPrefix(target, `\??\`)), filepath.Clean(r.Local)) {
		return link
	}
	os.MkdirAll(r.LinkDir, 0o700)
	os.Remove(link) // a stale link only; Remove never deletes a non-empty directory
	if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", link, r.Local).CombinedOutput(); err != nil {
		r.record("pair-link-failed", fmt.Sprintf("%v: %s", err, out))
		return r.Local
	}
	return link
}

func canonicalName(p string) string {
	var b strings.Builder
	for _, c := range strings.Trim(p, `\/`) {
		switch c {
		case ' ', '\\', '/', ':', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// writeMarker creates the pair marker if it does not exist yet.
func writeMarker(p string) error {
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	return os.WriteFile(p, []byte("pCloud Sync pair marker; do not delete\r\n"), 0o644)
}
