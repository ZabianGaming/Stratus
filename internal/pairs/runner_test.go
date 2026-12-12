package pairs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pcloudsync/internal/rcloneconf"
)

func rcloneBin(t *testing.T) string {
	t.Helper()
	p, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if e := os.Getenv("PCS_RCLONE"); e != "" { // CI / dependency canary
		p = e
	}
	if _, err := os.Stat(p); err != nil {
		t.Skip("official rclone not available")
	}
	return p
}

// fakeLease records acquisitions and can simulate loss.
type fakeLease struct {
	mu       sync.Mutex
	acquired int
	released int
	held     bool
	overlap  bool
	loseNow  bool
}

type fakeHeld struct {
	l    *fakeLease
	lost chan struct{}
}

func (f *fakeLease) Acquire(ctx context.Context, tree string) (Held, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held {
		f.overlap = true
	}
	f.held = true
	f.acquired++
	h := &fakeHeld{l: f, lost: make(chan struct{})}
	if f.loseNow {
		close(h.lost)
	}
	return h, nil
}

func (h *fakeHeld) Lost() <-chan struct{} { return h.lost }
func (h *fakeHeld) Release(context.Context) error {
	h.l.mu.Lock()
	h.l.held = false
	h.l.released++
	h.l.mu.Unlock()
	return nil
}

type rig struct {
	t      *testing.T
	r      *Runner
	local  string
	remote string
	lease  *fakeLease
}

func newRig(t *testing.T, mode Mode, localDir string) *rig {
	t.Helper()
	dir := t.TempDir()
	remote := filepath.Join(dir, "cloud")
	os.MkdirAll(remote, 0o755)
	if localDir == "" {
		localDir = filepath.Join(dir, "local")
	}
	os.MkdirAll(localDir, 0o755)
	enc, _ := rcloneconf.Encrypt([]byte("[pcs]\ntype = alias\nremote = "+remote+"\n"), "Pairs-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Pairs-Pass\r\n"), 0o600)
	l := &fakeLease{}
	r := &Runner{Pair: Pair{Name: "docs", Local: localDir, Remote: "pcs:", Mode: mode, ConfirmMirror: true},
		Rclone: rcloneBin(t), Config: conf, PasswordCommand: []string{helper},
		WorkDir: filepath.Join(dir, "w"), LogDir: dir, Lease: l, LinkDir: filepath.Join(dir, "links")}
	return &rig{t: t, r: r, local: localDir, remote: remote, lease: l}
}

func put(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func get(dir, rel string) string {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func (g *rig) run(op Op) Result {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return g.r.Execute(ctx, op)
}

func TestTwoWayLifecycle(t *testing.T) {
	g := newRig(t, TwoWay, "")
	put(t, g.remote, "shared.txt", "cloud copy")
	put(t, g.remote, "cloud-only.txt", "c")
	put(t, g.local, "shared.txt", "local copy")
	put(t, g.local, "local-only.txt", "l")

	if res := g.run(Run); res.Outcome != NeedsInit {
		t.Fatalf("first run without baseline: %+v", res)
	}
	prev := g.run(Preview)
	if prev.Outcome != OK || prev.Preview == nil || prev.Preview.Differ != 1 || prev.Preview.OnlyLocal != 1 || prev.Preview.OnlyRemote != 1 {
		t.Fatalf("preview: %+v %+v", prev, prev.Preview)
	}
	if get(g.local, "shared.txt") != "local copy" || get(g.remote, "shared.txt") != "cloud copy" {
		t.Fatal("preview changed files")
	}
	if res := g.run(Init); res.Outcome != OK {
		t.Fatalf("init: %+v", res)
	}
	// Both versions of the differing file survive on both sides.
	for _, side := range []string{g.local, g.remote} {
		ents, _ := os.ReadDir(side)
		versions := map[string]bool{}
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "shared") {
				versions[get(side, e.Name())] = true
			}
		}
		if !versions["cloud copy"] || !versions["local copy"] {
			t.Fatalf("%s lost a version: %v", side, versions)
		}
	}
	if get(g.remote, "local-only.txt") != "l" || get(g.local, "cloud-only.txt") != "c" {
		t.Fatal("init did not merge one-sided files")
	}

	put(t, g.local, "new-local.txt", "nl")
	put(t, g.remote, "new-cloud.txt", "nc")
	if res := g.run(Run); res.Outcome != OK {
		t.Fatalf("run: %+v", res)
	}
	if get(g.remote, "new-local.txt") != "nl" || get(g.local, "new-cloud.txt") != "nc" {
		t.Fatal("changes not exchanged")
	}
	if g.lease.acquired != 2 || g.lease.released != 2 || g.lease.overlap { // init + run; preview and needs-init take no lease
		t.Fatalf("lease use: %+v", g.lease)
	}
}

func initPair(t *testing.T, g *rig, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		put(t, g.local, fmt.Sprintf("f%02d.txt", i), fmt.Sprint(i))
	}
	if res := g.run(Init); res.Outcome != OK {
		t.Fatalf("init: %+v", res)
	}
}

func TestMassDeleteIsHeldUntilApproved(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 20)
	for i := 0; i < 12; i++ {
		os.Remove(filepath.Join(g.local, fmt.Sprintf("f%02d.txt", i)))
	}
	if res := g.run(Run); res.Outcome != DeletesHeld {
		t.Fatalf("mass delete: %+v", res)
	}
	if get(g.remote, "f00.txt") != "0" {
		t.Fatal("cloud file deleted while held")
	}
	if res := g.run(Approve); res.Outcome != OK {
		t.Fatalf("approve: %+v", res)
	}
	if get(g.remote, "f00.txt") != "<missing>" || get(g.remote, "f15.txt") != "15" {
		t.Fatal("approved deletes not applied exactly")
	}
}

func TestMissingLocalFolderFailsClosed(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 5)
	os.RemoveAll(g.local)
	res := g.run(Run)
	if res.Outcome == OK {
		t.Fatalf("run with missing local folder: %+v", res)
	}
	if get(g.remote, "f03.txt") != "3" {
		t.Fatal("cloud files deleted because the local folder vanished")
	}
}

func TestLostLeaseCancelsRun(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 3)
	g.lease.loseNow = true
	if res := g.run(Run); res.Outcome != LeaseLost {
		t.Fatalf("run with lost lease: %+v", res)
	}
}

func TestOneWayModes(t *testing.T) {
	up := newRig(t, Upload, "")
	put(t, up.remote, "cloud-extra.txt", "x")
	initPair(t, up, 3)
	os.Remove(filepath.Join(up.local, "f00.txt"))
	if res := up.run(Run); res.Outcome != OK {
		t.Fatalf("upload: %+v", res)
	}
	if get(up.remote, "f00.txt") != "0" || get(up.remote, "cloud-extra.txt") != "x" {
		t.Fatal("upload mode deleted cloud files")
	}

	bk := newRig(t, Backup, "")
	initPair(t, bk, 2)
	put(t, bk.local, "f01.txt", "edited")
	if res := bk.run(Run); res.Outcome != OK {
		t.Fatalf("backup: %+v", res)
	}
	found := false
	filepath.Walk(filepath.Join(bk.remote, ".pcs", "backup"), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() && fi.Name() == "f01.txt" {
			b, _ := os.ReadFile(p)
			found = string(b) == "1"
		}
		return nil
	})
	if get(bk.remote, "f01.txt") != "edited" || !found {
		t.Fatal("backup mode did not keep the overwritten version")
	}

	mi := newRig(t, Mirror, "")
	put(t, mi.remote, "stale.txt", "s")
	initPair(t, mi, 3)
	if get(mi.remote, "stale.txt") != "<missing>" {
		t.Fatal("mirror did not remove cloud extras")
	}
	os.RemoveAll(mi.local)
	if res := mi.run(Run); res.Outcome == OK || get(mi.remote, "f01.txt") != "1" {
		t.Fatalf("mirror with missing local folder deleted cloud data: %+v", res)
	}

	dn := newRig(t, Download, "")
	put(t, dn.remote, "a.txt", "a")
	put(t, dn.local, "local-extra.txt", "l")
	if res := dn.run(Init); res.Outcome != OK {
		t.Fatalf("download init: %+v", res)
	}
	if res := dn.run(Run); res.Outcome != OK || get(dn.local, "a.txt") != "a" || get(dn.local, "local-extra.txt") != "l" {
		t.Fatalf("download: %+v", res)
	}
}

func TestDeepLocalPathUsesShortAlias(t *testing.T) {
	deep := t.TempDir()
	for len(deep) < 200 {
		deep = filepath.Join(deep, "a-fairly-long-folder-name")
	}
	g := newRig(t, TwoWay, deep)
	initPair(t, g, 2)
	put(t, g.local, "x.txt", "x")
	if res := g.run(Run); res.Outcome != OK || get(g.remote, "x.txt") != "x" {
		t.Fatalf("deep path run: %+v", res)
	}
	// Deleting the junction folder must never delete the pair's files.
	if err := os.RemoveAll(g.r.LinkDir); err != nil {
		t.Fatal(err)
	}
	if get(g.local, "x.txt") != "x" || get(g.local, "f00.txt") != "0" {
		t.Fatal("removing the junction deleted the target's files")
	}
}

func TestPartialFilesNeverSync(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 1)
	put(t, g.local, "big.iso.partial", "half")
	put(t, g.remote, "other.partial", "half")
	if res := g.run(Run); res.Outcome != OK {
		t.Fatalf("run: %+v", res)
	}
	if get(g.remote, "big.iso.partial") != "<missing>" || get(g.local, "other.partial") != "<missing>" {
		t.Fatal(".partial file synced")
	}
}

func TestEmptiedLocalFolderFailsClosed(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 10)
	ents, _ := os.ReadDir(g.local)
	for _, e := range ents { // e.g. a wiped or replaced folder: marker gone too
		os.Remove(filepath.Join(g.local, e.Name()))
	}
	if res := g.run(Run); res.Outcome != RootMissing {
		t.Fatalf("emptied folder: %+v", res)
	}
	if get(g.remote, "f05.txt") != "5" {
		t.Fatal("cloud files deleted after the local folder was emptied")
	}
}

// TestFullMirrorSeedsFromEmptyFolder (P3-2b): a whole-account two-way pair
// on an empty folder previews as downloads only, then init downloads
// everything except the agent's lease area and root sentinels.
func TestFullMirrorSeedsFromEmptyFolder(t *testing.T) {
	g := newRig(t, TwoWay, "")
	for i := 0; i < 5; i++ {
		put(t, g.remote, fmt.Sprintf("Photos/%d.jpg", i), fmt.Sprint(i))
	}
	put(t, g.remote, "Docs/a.txt", "a")
	put(t, g.remote, ".pcs/leases/account/h_x", "lease")
	put(t, g.remote, ".pcs-root", "sentinel")
	prev := g.run(Preview)
	if prev.Preview == nil || prev.Preview.OnlyRemote != 6 || prev.Preview.OnlyLocal != 0 || prev.Preview.Differ != 0 {
		t.Fatalf("seed preview: %+v %+v", prev, prev.Preview)
	}
	if res := g.run(Init); res.Outcome != OK {
		t.Fatalf("seed: %+v", res)
	}
	if get(g.local, "Photos/4.jpg") != "4" || get(g.local, "Docs/a.txt") != "a" {
		t.Fatal("mirror not seeded")
	}
	if get(g.local, ".pcs/leases/account/h_x") != "<missing>" || get(g.local, ".pcs-root") != "<missing>" {
		t.Fatal("agent metadata mirrored locally")
	}
	put(t, g.local, "Docs/b.txt", "b")
	if res := g.run(Run); res.Outcome != OK || get(g.remote, "Docs/b.txt") != "b" {
		t.Fatalf("mirror run: %+v", res)
	}
}

// TestSecondDeviceInitKeepsExistingMarker: a later device's init must not
// rewrite the cloud marker; on a small tree that made every earlier device
// abort with "all files were changed" (found by the live five-device matrix).
func TestSecondDeviceInitKeepsExistingMarker(t *testing.T) {
	a := newRig(t, TwoWay, "")
	initPair(t, a, 1)
	before, _ := os.Stat(filepath.Join(a.remote, CheckFile))
	b := newRig(t, TwoWay, "")
	b.r.Config, b.r.PasswordCommand, b.remote = a.r.Config, a.r.PasswordCommand, a.remote
	time.Sleep(1100 * time.Millisecond) // a rewrite would get a later mtime
	if res := b.run(Init); res.Outcome != OK {
		t.Fatalf("device B init: %+v", res)
	}
	after, _ := os.Stat(filepath.Join(a.remote, CheckFile))
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("second device's init rewrote the cloud marker")
	}
	put(t, a.local, "next.txt", "n")
	if res := a.run(Run); res.Outcome != OK {
		t.Fatalf("first device after second init: %+v", res)
	}
}

func TestAllFilesChangedIsASafetyHold(t *testing.T) {
	if o, _ := classify(`ERROR : Safety abort: all files were changed on Path2 "x:". Run with --force if desired.`, errors.New("exit 7")); o != DeletesHeld {
		t.Fatalf("classified as %s", o)
	}
}

func TestOneWayPairNeedsInitBeforeFirstRun(t *testing.T) {
	g := newRig(t, Backup, "")
	if res := g.run(Run); res.Outcome != NeedsInit {
		t.Fatalf("uninitialized backup pair: %+v", res)
	}
	initPair(t, g, 1)
	os.Remove(filepath.Join(g.local, CheckFile))
	if res := g.run(Run); res.Outcome != RootMissing {
		t.Fatalf("initialized pair with marker gone: %+v", res)
	}
}
