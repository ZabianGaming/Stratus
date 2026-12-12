package ondemand

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"pcloudsync/internal/rcloneconf"
)

const recallOnDataAccess = 0x00400000

func dehydrated(t *testing.T, p string) bool {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Sys().(*syscall.Win32FileAttributeData).FileAttributes&recallOnDataAccess != 0
}

func startFixture(t *testing.T, files map[string]string) (*Worker, string) {
	t.Helper()
	bin := pcsRclone(t)
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote")
	os.MkdirAll(remote, 0o755)
	os.WriteFile(filepath.Join(remote, ".pcs-root"), []byte("x"), 0o600)
	for n, c := range files {
		os.WriteFile(filepath.Join(remote, n), []byte(c), 0o600)
	}
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Cache-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Cache-Pass\r\n"), 0o600)
	w := &Worker{Root: Root{Name: "fx", Remote: "fx:", Local: filepath.Join(dir, "root")},
		Bin: bin, Config: conf, StateDir: filepath.Join(dir, "state"), LogDir: dir,
		PasswordCommand: []string{helper}}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		cmd.Wait()
		w.Unregister(context.Background())
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := w.Status(context.Background())
		if err == nil && st.TrackedFiles == len(files) {
			return w, remote
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine not ready: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestFreeNeverEvictsPinnedOpenOrDirtyFiles (ADR-0007, P2-5) on real CFAPI.
func TestFreeNeverEvictsPinnedOpenOrDirtyFiles(t *testing.T) {
	w, remote := startFixture(t, map[string]string{"clean.txt": "clean", "pinned.txt": "pinned",
		"open.txt": "open", "dirty.txt": "dirty"})
	ctx := context.Background()
	for _, n := range []string{"clean.txt", "pinned.txt", "open.txt", "dirty.txt"} {
		if _, err := os.ReadFile(filepath.Join(w.Local, n)); err != nil { // hydrate
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("attrib", "+P", filepath.Join(w.Local, "pinned.txt")).CombinedOutput(); err != nil {
		t.Fatalf("attrib: %v %s", err, out)
	}
	h, err := os.Open(filepath.Join(w.Local, "open.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := os.WriteFile(filepath.Join(w.Local, "dirty.txt"), []byte("edited locally"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, n := range []string{"pinned.txt", "open.txt", "dirty.txt", "clean.txt"} {
		err := w.Free(ctx, n)
		t.Logf("free %s: %v", n, err)
	}
	if !dehydrated(t, filepath.Join(w.Local, "clean.txt")) {
		t.Error("control: clean unpinned file was not freed")
	}
	for _, n := range []string{"pinned.txt", "open.txt", "dirty.txt"} {
		if dehydrated(t, filepath.Join(w.Local, n)) {
			t.Errorf("%s was evicted", n)
		}
	}
	// The local edit is never lost: it reaches the remote.
	deadline := time.Now().Add(30 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(remote, "dirty.txt"))
		if string(b) == "edited locally" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dirty edit not uploaded: remote has %q", b)
		}
		time.Sleep(300 * time.Millisecond)
	}
}
