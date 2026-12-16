package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/pairs"
	"pcloudsync/internal/rcloneconf"
)

// lowSpaceRig runs a real pair loop (official rclone, local alias remote) with
// a fake free-space reading.
func lowSpaceRig(t *testing.T, files int) (*pairManager, chan pairs.Op, string, string, *atomic.Uint64) {
	t.Helper()
	return pairRig(t, files, nil)
}

// pairRig is lowSpaceRig with setup applied to the manager before its loop
// starts (fields the loop reads must not change under it).
func pairRig(t *testing.T, files int, setup func(*pairManager)) (*pairManager, chan pairs.Op, string, string, *atomic.Uint64) {
	t.Helper()
	rcl, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if _, err := os.Stat(rcl); err != nil {
		t.Skip("rclone not available")
	}
	dir := t.TempDir()
	cloud, local := filepath.Join(dir, "cloud"), filepath.Join(dir, "local")
	os.MkdirAll(cloud, 0o755)
	os.MkdirAll(local, 0o755)
	for i := 0; i < files; i++ {
		os.WriteFile(filepath.Join(cloud, fmt.Sprintf("f%03d.txt", i)), make([]byte, 4096), 0o600)
	}
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+cloud+"\n"), "Space-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Space-Pass\r\n"), 0o600)
	free := &atomic.Uint64{}
	m := newTestPairs(t)
	free.Store(1 << 40)
	m.freeBytes = func(string) (uint64, uint64, error) { return free.Load(), 1 << 40, nil }
	m.minFree, m.spaceTick = 20<<30, 5*time.Millisecond
	r := &pairs.Runner{Pair: pairs.Pair{Name: "docs", Local: local, Remote: "fx:", Mode: pairs.TwoWay, SingleWriter: true},
		Rclone: rcl, Config: conf, PasswordCommand: []string{helper}, WorkDir: filepath.Join(dir, "w"), LogDir: dir}
	kick := make(chan pairs.Op, 4)
	m.state["docs"] = &pairState{Name: "docs", State: "idle"}
	m.kicks["docs"] = kick
	if setup != nil {
		setup(m)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.loop(ctx, r, kick)
	return m, kick, local, cloud, free
}

func pairStateOf(m *pairManager) pairState { return m.status()[0] }

func waitState(t *testing.T, m *pairManager, want string) pairState {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if s := pairStateOf(m); s.State == want {
			return s
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state %q never reached: %+v", want, pairStateOf(m))
	return pairState{}
}

// ADR-0016: a downloading sync does not start while its drive is low, and
// starts by itself once there is room.
func TestLowSpaceHoldsDownloadsUntilThereIsRoom(t *testing.T) {
	m, kick, local, _, free := lowSpaceRig(t, 3)
	free.Store(5 << 30)
	s := waitState(t, m, "low-space")
	if s.LastDetail == "" {
		t.Fatal("low-space without a reason")
	}
	if ents, _ := os.ReadDir(local); len(ents) != 0 {
		t.Fatalf("downloaded while low on space: %d entries", len(ents))
	}
	free.Store(100 << 30)
	kick <- pairs.Run // the loop re-checks every minute; don't wait for it
	waitState(t, m, "idle")
	if _, err := os.Stat(filepath.Join(local, "f000.txt")); err != nil {
		t.Fatal("first sync did not run once space was free")
	}
}

// A download that runs the drive low is stopped, reported, and recovers later.
func TestLowSpaceStopsARunningDownload(t *testing.T) {
	m, kick, local, _, free := lowSpaceRig(t, 300)
	free.Store(100 << 30)
	waitState(t, m, "running")
	free.Store(1 << 30)
	waitState(t, m, "low-space")
	free.Store(100 << 30)
	kick <- pairs.Run
	deadline := time.Now().Add(90 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(local, "f299.txt")); err == nil && pairStateOf(m).State == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not recover: %+v", pairStateOf(m))
		}
		time.Sleep(200 * time.Millisecond)
	}
}
