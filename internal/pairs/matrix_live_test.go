package pairs

// Five-device matrix (P3-3, H05) against the owner-approved sandbox only.
// Devices A-D run two-way pairs with the real account lease; device E runs the
// CFAPI engine (pcs-rclone ondemand) on the same cloud folder. Every distinct
// version written is tracked; after convergence each must exist somewhere in
// the cloud (as the file or as a conflict copy): no silent loss.
//
//	PCS_LIVE=1 go test -run TestLiveFiveDeviceMatrix -timeout 60m ./internal/pairs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"pcloudsync/internal/lease"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/rcloneconf"
)

const matrixDir = "p3-matrix"

type matrix struct {
	t        *testing.T
	conf     string
	rclone   string
	remote   string // pcs-sandbox:p3-matrix
	devices  []*Runner
	e        *ondemand.Worker
	mu       sync.Mutex
	versions map[string]string // content -> where written (scenario/device)
	report   []string
}

func (m *matrix) cli(args ...string) (string, error) {
	out, err := exec.Command(m.rclone, append([]string{"--config", m.conf, "--tpslimit", "5"}, args...)...).CombinedOutput()
	return string(out), err
}

func (m *matrix) write(dir, rel, tag string) {
	m.t.Helper()
	content := fmt.Sprintf("%s@%d", tag, time.Now().UnixNano())
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		m.t.Fatal(err)
	}
	m.mu.Lock()
	m.versions[content] = tag + " " + rel
	m.mu.Unlock()
}

func (m *matrix) run(i int) Result {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return m.devices[i].Execute(ctx, Run)
}

// concurrently runs the given devices at the same moment.
func (m *matrix) concurrently(idx ...int) []Result {
	res := make([]Result, len(idx))
	var wg sync.WaitGroup
	for k, i := range idx {
		wg.Add(1)
		go func(k, i int) { defer wg.Done(); res[k] = m.run(i) }(k, i)
	}
	wg.Wait()
	return res
}

func (m *matrix) waitEngineIdle() {
	deadline := time.Now().Add(3 * time.Minute)
	idleSince := time.Time{}
	for time.Now().Before(deadline) {
		st, err := m.e.Status(context.Background())
		if err == nil && st.Phase == "idle" && st.PendingCount == 0 {
			if idleSince.IsZero() {
				idleSince = time.Now()
			} else if time.Since(idleSince) > 8*time.Second {
				return
			}
		} else {
			idleSince = time.Time{}
		}
		time.Sleep(time.Second)
	}
	m.t.Log("engine did not settle within 3 minutes")
}

// converge: every bisync device runs twice in sequence; the engine is
// nudged with a full pass via the change wake and given time to settle.
func (m *matrix) converge() {
	for round := 0; round < 2; round++ {
		for i := range m.devices {
			if r := m.run(i); r.Outcome != OK {
				m.t.Logf("converge round %d device %c: %s %s", round, 'A'+i, r.Outcome, r.Detail)
			}
		}
		if m.e != nil {
			m.waitEngineIdle()
		}
	}
}

func (m *matrix) cloudContents() map[string]string {
	out, err := m.cli("lsjson", "-R", "--files-only", m.remote)
	if err != nil {
		m.t.Fatalf("lsjson: %v %s", err, out)
	}
	var items []struct{ Path string }
	json.Unmarshal([]byte(out), &items)
	got := map[string]string{}
	tmp := m.t.TempDir()
	if o, err := m.cli("copy", m.remote, tmp, "--exclude", ".pcs/**"); err != nil {
		m.t.Fatalf("download for verification: %v %s", err, o)
	}
	filepath.Walk(tmp, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(tmp, p)
			got[string(b)] = filepath.ToSlash(rel)
		}
		return nil
	})
	_ = items
	return got
}

func (m *matrix) verify(scenario string) {
	m.t.Helper()
	got := m.cloudContents()
	local := map[string]bool{}
	dirs := []string{}
	for _, d := range m.devices {
		dirs = append(dirs, d.Local)
	}
	if m.e != nil {
		dirs = append(dirs, m.e.Local)
	}
	for _, d := range dirs {
		filepath.Walk(d, func(p string, fi os.FileInfo, err error) error {
			if err == nil && !fi.IsDir() && fi.Size() < 4096 && fi.Sys().(*syscall.Win32FileAttributeData).FileAttributes&0x00400000 == 0 {
				b, _ := os.ReadFile(p)
				local[string(b)] = true
			}
			return nil
		})
	}
	var lost, unpropagated []string
	m.mu.Lock()
	for content, where := range m.versions {
		if strings.HasPrefix(where, scenario) {
			if _, ok := got[content]; !ok {
				if local[content] {
					unpropagated = append(unpropagated, where)
				} else {
					lost = append(lost, where)
				}
			}
		}
	}
	m.mu.Unlock()
	sort.Strings(lost)
	sort.Strings(unpropagated)
	if len(unpropagated) > 0 {
		m.t.Errorf("%s: versions not in the cloud after convergence (still local): %v", scenario, unpropagated)
	}
	line := fmt.Sprintf("%s: %d versions written, %d lost %v, %d unpropagated %v", scenario, m.countVersions(scenario), len(lost), lost, len(unpropagated), unpropagated)
	m.report = append(m.report, line)
	m.t.Log(line)
	if len(lost) > 0 {
		m.t.Errorf("silent loss in %s: %v", scenario, lost)
	}
}

func (m *matrix) countVersions(prefix string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, w := range m.versions {
		if strings.HasPrefix(w, prefix) {
			n++
		}
	}
	return n
}

func TestLiveFiveDeviceMatrix(t *testing.T) {
	if os.Getenv("PCS_LIVE") != "1" {
		t.Skip("set PCS_LIVE=1 to run against the pCloud sandbox")
	}
	conf := filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "sandbox", "rclone.conf")
	plain, err := os.ReadFile(conf)
	if err != nil {
		t.Skip("sandbox config not present")
	}
	secs, _ := rcloneconf.Parse(plain)
	sec := secs["pcs-sandbox"]
	root, err := strconv.ParseUint(sec["root_folder_id"], 10, 64)
	if err != nil || root == 0 {
		t.Fatal("sandbox remote is not scoped by root_folder_id; refusing")
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	json.Unmarshal([]byte(sec["token"]), &tok)
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	pcs, _ := filepath.Abs("../../.tools/out/pcs-rclone.exe")
	for _, b := range []string{rcl, pcs} {
		if _, err := os.Stat(b); err != nil {
			t.Skip("binary missing: " + b)
		}
	}
	m := &matrix{t: t, conf: conf, rclone: rcl, remote: "pcs-sandbox:" + matrixDir, versions: map[string]string{}}
	m.cli("purge", m.remote)
	if out, err := m.cli("mkdir", m.remote); err != nil {
		t.Fatalf("mkdir: %v %s", err, out)
	}
	defer func() {
		os.WriteFile(filepath.Join("..", "..", ".poc-fixtures", "p3-matrix-last-run.txt"),
			[]byte(strings.Join(m.report, "\n")+"\n"), 0o644)
		m.cli("purge", m.remote)
		m.cli("purge", "pcs-sandbox:.pcs")
	}()

	api := pcloudapi.New("https://"+sec["hostname"], tok.AccessToken)
	api.MinInterval = 400 * time.Millisecond // shared pacing for all lease traffic
	base := t.TempDir()
	if os.Getenv("PCS_MATRIX_KEEP") == "1" { // keep logs and folders for diagnosis
		base, _ = filepath.Abs(filepath.Join("..", "..", ".poc-fixtures", "p3-matrix"))
		os.RemoveAll(base)
		os.MkdirAll(base, 0o755)
	}
	only := os.Getenv("PCS_MATRIX_ONLY")
	dummyPw := []string{"cmd.exe", "/c", "echo", "unused"} // plaintext sandbox config: never called
	for i := 0; i < 4; i++ {
		name := string(rune('a' + i))
		r := &Runner{Pair: Pair{Name: "dev" + name, Local: filepath.Join(base, "dev-"+name), Remote: m.remote, Mode: TwoWay},
			Rclone: rcl, Config: conf, PasswordCommand: dummyPw, WorkDir: filepath.Join(base, "w-"+name),
			LogDir: base, LinkDir: filepath.Join(base, "links"), TPSLimit: 4,
			Lease: ManagerLeaser{M: &lease.Manager{API: api, Root: root, Device: "matrix-" + name, TTL: 5 * time.Minute,
				Margin: time.Minute, Poll: 2 * time.Second}}}
		os.MkdirAll(r.Local, 0o755)
		m.devices = append(m.devices, r)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		res := r.Execute(ctx, Init)
		cancel()
		if res.Outcome != OK {
			t.Fatalf("init device %s: %+v", name, res)
		}
	}
	withE := os.Getenv("PCS_MATRIX_CFAPI") != "0"
	// Device E: CFAPI engine on the same cloud folder.
	sentinel := filepath.Join(base, ".pcs-root")
	os.WriteFile(sentinel, []byte("matrix"), 0o644)
	m.cli("copyto", sentinel, m.remote+"/.pcs-root")
	m.e = &ondemand.Worker{Root: ondemand.Root{Name: "deve", Remote: m.remote, Local: filepath.Join(base, "dev-e")},
		Bin: pcs, Config: conf, StateDir: filepath.Join(base, "state-e"), LogDir: base, PasswordCommand: dummyPw,
		WriteGate: os.Getenv("PCS_MATRIX_GATE") != "0"}
	devE := m.e.Local
	if withE {
		ectx, ecancel := context.WithCancel(context.Background())
		ecmd := m.e.Command(ectx)
		if err := ecmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { ecancel(); ecmd.Wait(); m.e.Unregister(context.Background()) }()
		if m.e.WriteGate { // fork P-08: E writes the cloud only while holding the account lease
			el := ManagerLeaser{M: &lease.Manager{API: api, Root: root, Device: "matrix-e", TTL: 5 * time.Minute,
				Margin: time.Minute, Poll: 2 * time.Second}}
			g := &ondemand.GateController{T: m.e, Poll: 2 * time.Second,
				Acquire: func(ctx context.Context) (ondemand.Held, error) { return el.Acquire(ctx, LeaseTree) },
				Log:     func(kind, detail string) { t.Logf("E %s %s", kind, detail) }}
			go g.Run(ectx)
		}
		m.waitEngineIdle()
	} else {
		m.e = nil
	}
	dev := func(i int) string { return m.devices[i].Local }

	// Seed shared files from A and converge.
	for _, f := range []string{"s1/shared.txt", "s2/victim.txt", "s3/doc.txt", "s4/offline.txt", "s6/mixed.txt"} {
		m.write(dev(0), f, "seed")
	}
	for i := 0; i < 20; i++ {
		m.write(dev(0), fmt.Sprintf("s5/f%02d.txt", i), "seed")
	}
	m.converge()

	if only == "" || only == "S1" {
		// S1: the same file edited on A and B, both run at the same moment.
		m.write(dev(0), "s1/shared.txt", "S1 A")
		m.write(dev(1), "s1/shared.txt", "S1 B")
		m.concurrently(0, 1)
		m.converge()
		m.verify("S1")
	}

	if only == "" || only == "S2" {
		// S2: delete on A vs edit on C, concurrent.
		os.Remove(filepath.Join(dev(0), "s2", "victim.txt"))
		m.write(dev(2), "s2/victim.txt", "S2 C")
		m.concurrently(0, 2)
		m.converge()
		m.verify("S2")
	}

	if only == "" || only == "S3" {
		// S3: rename on B vs edit on D, concurrent.
		os.Rename(filepath.Join(dev(1), "s3", "doc.txt"), filepath.Join(dev(1), "s3", "renamed.txt"))
		m.write(dev(3), "s3/doc.txt", "S3 D")
		m.concurrently(1, 3)
		m.converge()
		m.verify("S3")
	}

	if only == "" || only == "S4" {
		// S4: D is offline (does not run) while A and B edit; D edits too, then reconnects.
		m.write(dev(0), "s4/offline.txt", "S4 A")
		m.run(0)
		m.write(dev(1), "s4/other.txt", "S4 B")
		m.run(1)
		m.write(dev(3), "s4/offline.txt", "S4 D-offline")
		m.run(3)
		m.converge()
		m.verify("S4")
	}

	if only == "" || only == "S5" {
		// S5: stale-listing race: all four devices edit different files and one
		// shared file, then all run at the same moment (Phase 0: 10/10 lost without the lease).
		for i := 0; i < 4; i++ {
			m.write(dev(i), fmt.Sprintf("s5/f%02d.txt", i*4), fmt.Sprintf("S5 %c", 'A'+i))
			m.write(dev(i), "s5/f19.txt", fmt.Sprintf("S5 %c-shared", 'A'+i))
		}
		m.concurrently(0, 1, 2, 3)
		m.converge()
		m.verify("S5")
	}

	if m.e == nil {
		return
	}
	// S6: CFAPI device E and bisync device A edit the same file at once.
	m.waitEngineIdle()
	m.write(devE, "s6/mixed.txt", "S6 E")
	m.write(dev(0), "s6/mixed.txt", "S6 A")
	m.run(0)
	m.waitEngineIdle()
	m.converge()
	m.verify("S6")

	// S7: E edits files while A and B, which edit the same files, run bisync at
	// the same moment (the race fork P-08 closes: an engine upload landing
	// between a bisync listing and its writes).
	for i := 0; i < 4; i++ {
		f := fmt.Sprintf("s5/f%02d.txt", i)
		m.write(devE, f, "S7 E")
		m.write(dev(0), f, "S7 A")
		m.write(dev(1), f, "S7 B")
	}
	m.concurrently(0, 1)
	m.waitEngineIdle()
	m.converge()
	m.verify("S7")
}
