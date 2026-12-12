package pairs

// Phase 5 fault injection for folder pairs and the full mirror (local fixtures,
// real rclone bisync). Pass rule (TEST_PLAN): no silent loss, and no deletion
// propagated from a fault. Each test records the outcome the owner would see.

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/rcloneconf"
)

// snapshot maps relative path -> content for every regular file under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			b, _ := os.ReadFile(p)
			out[filepath.ToSlash(rel)] = string(b)
		}
		return nil
	})
	return out
}

// noLoss checks that every version in want still exists on either side (as the
// file or as a conflict copy of it).
func noLoss(t *testing.T, g *rig, want map[string]string) {
	t.Helper()
	have := map[string]bool{}
	for _, side := range []string{g.local, g.remote} {
		for _, c := range snapshot(t, side) {
			have[c] = true
		}
	}
	for rel, c := range want {
		if !have[c] {
			t.Errorf("version of %s lost: %q", rel, c)
		}
	}
}

// converged runs until OK (at most n tries) and returns the outcomes seen.
func converged(g *rig, n int) []Outcome {
	var seen []Outcome
	for i := 0; i < n; i++ {
		res := g.run(Run)
		seen = append(seen, res.Outcome)
		if res.Outcome == OK {
			break
		}
		g.t.Logf("attempt %d: %s %s", i+1, res.Outcome, res.Detail)
	}
	return seen
}

func TestFaultBisyncKilledMidRunRecoversWithoutLoss(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 5)
	want := map[string]string{}
	big := strings.Repeat("x", 64<<10)
	for i := 0; i < 400; i++ {
		rel := fmt.Sprintf("new/n%03d.txt", i)
		put(t, g.local, rel, big+rel)
		want[rel] = big + rel
	}
	put(t, g.remote, "f01.txt", "cloud edit")
	want["f01.txt"] = "cloud edit"

	// Kill rclone part-way through (context cancel kills the process).
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(700 * time.Millisecond); cancel() }()
	res := g.r.Execute(ctx, Run)
	t.Logf("killed run: %s", res.Outcome)
	if g.lease.held {
		t.Fatal("lease still held after the run was killed")
	}

	seen := converged(g, 3)
	if seen[len(seen)-1] != OK {
		t.Fatalf("did not recover after a killed run: %v", seen)
	}
	noLoss(t, g, want)
	if l, r := snapshot(t, g.local), snapshot(t, g.remote); len(l) != len(r) {
		t.Fatalf("sides differ after recovery: %d local, %d cloud", len(l), len(r))
	}
}

// setRemote rewrites the rig's config so "pcs:" points somewhere else.
func setRemote(t *testing.T, g *rig, section string) {
	t.Helper()
	enc, _ := rcloneconf.Encrypt([]byte("[pcs]\n"+section+"\n"), "Pairs-Pass")
	if err := os.WriteFile(g.r.Config, enc, 0o600); err != nil {
		t.Fatal(err)
	}
}

// webdavCloud serves the rig's cloud folder over WebDAV on a fixed loopback
// port, so the remote (and bisync's session name) stays the same while the
// server is stopped and started: a real network outage, not a config change.
type webdavCloud struct {
	t    *testing.T
	g    *rig
	addr string
	cmd  *exec.Cmd
}

func (w *webdavCloud) start() {
	w.t.Helper()
	w.cmd = exec.Command(w.g.r.Rclone, "serve", "webdav", w.g.remote, "--addr", w.addr)
	if err := w.cmd.Start(); err != nil {
		w.t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if c, err := net.Dial("tcp", w.addr); err == nil {
			c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.t.Fatal("webdav server did not start")
}

func (w *webdavCloud) stop() {
	if w.cmd != nil && w.cmd.Process != nil {
		w.cmd.Process.Kill()
		w.cmd.Wait()
		w.cmd = nil
	}
}

func TestFaultCloudUnreachableNeverDeletes(t *testing.T) {
	g := newRig(t, TwoWay, "")
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	cloud := &webdavCloud{t: t, g: g, addr: addr}
	cloud.start()
	defer cloud.stop()
	setRemote(t, g, "type = webdav\nurl = http://"+addr+"/\nvendor = rclone")
	initPair(t, g, 5)
	if res := g.run(Run); res.Outcome != OK { // a normal run first, as in daily use
		t.Fatalf("run: %+v", res)
	}

	put(t, g.local, "during-outage.txt", "o")
	before := snapshot(t, g.local)
	cloud.stop() // network outage
	for i := 0; i < 2; i++ {
		res := g.run(Run)
		t.Logf("outage run %d: %s %s", i+1, res.Outcome, firstLine(res.Detail))
		if res.Outcome == OK {
			t.Fatal("run against an unreachable cloud reported OK")
		}
		if res.Outcome == NeedsInit || res.Outcome == DeletesHeld {
			t.Fatalf("an outage must be retried, not wait for the owner: %s %s", res.Outcome, res.Detail)
		}
	}
	if got := snapshot(t, g.local); len(got) != len(before) {
		t.Fatalf("local files changed during the outage: %d -> %d", len(before), len(got))
	}
	cloud.start() // back online
	if seen := converged(g, 3); seen[len(seen)-1] != OK {
		t.Fatalf("did not recover after the outage: %v", seen)
	}
	if get(g.remote, "during-outage.txt") != "o" || get(g.remote, "f00.txt") != "0" {
		t.Fatal("changes from the outage were not synced or cloud files went missing")
	}
}

func TestFaultLockedFileIsRetriedNotLost(t *testing.T) {
	g := newRig(t, TwoWay, "")
	initPair(t, g, 5)
	put(t, g.local, "f02.txt", "edited while open")
	put(t, g.local, "other.txt", "o")
	// Hold f02.txt open with no sharing, as an editor with an exclusive lock would.
	p, _ := windows.UTF16PtrFromString(filepath.Join(g.local, "f02.txt"))
	h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	res := g.run(Run)
	t.Logf("run with a locked file: %s %s", res.Outcome, firstLine(res.Detail))
	windows.CloseHandle(h)
	if get(g.local, "f02.txt") != "edited while open" {
		t.Fatal("locked file changed")
	}
	if seen := converged(g, 3); seen[len(seen)-1] != OK {
		t.Fatalf("did not recover after unlock: %v", seen)
	}
	if get(g.remote, "f02.txt") != "edited while open" || get(g.remote, "other.txt") != "o" {
		t.Fatalf("edit not uploaded after unlock: %q", get(g.remote, "f02.txt"))
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func TestFaultCorruptBaselineNeverDeletes(t *testing.T) {
	for name, corrupt := range map[string]func(string) error{
		"garbage":   func(p string) error { return os.WriteFile(p, []byte("\x00\x01 not a listing \xff"), 0o600) },
		"truncated": func(p string) error { return os.WriteFile(p, nil, 0o600) },
		"deleted":   func(p string) error { return os.Remove(p) },
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t, TwoWay, "")
			initPair(t, g, 8)
			lists, _ := filepath.Glob(filepath.Join(g.r.WorkDir, "*.lst"))
			if len(lists) == 0 {
				t.Fatal("no bisync listings found")
			}
			for _, l := range lists {
				if err := corrupt(l); err != nil {
					t.Fatal(err)
				}
			}
			before := len(snapshot(t, g.local))
			res := g.run(Run)
			t.Logf("outcome with %s baseline: %s", name, res.Outcome)
			if l, r := len(snapshot(t, g.local)), len(snapshot(t, g.remote)); l != before || r < 8 {
				t.Fatalf("files deleted after baseline corruption: local %d->%d, cloud %d", before, l, r)
			}
			if res.Outcome == OK {
				return // bisync rebuilt safely from both sides
			}
			if res.Outcome != NeedsInit && res.Outcome != Failed && res.Outcome != DeletesHeld {
				t.Fatalf("unexpected outcome %s", res.Outcome)
			}
		})
	}
}
