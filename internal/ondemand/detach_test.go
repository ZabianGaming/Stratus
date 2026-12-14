package ondemand

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"pcloudsync/internal/rcloneconf"
	"pcloudsync/internal/winfs"
)

// TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders is the evidence
// behind Stop for Cloud Files folders (ADR-0014), on real CFAPI: once the
// engine is stopped, unregistering turns downloaded files into ordinary files,
// removes cloud-only placeholders (which could no longer be opened) and keeps
// folders. The remote is never touched.
func TestStoppedRootDetachKeepsDownloadsAndRemovesPlaceholders(t *testing.T) {
	bin := pcsRclone(t)
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote")
	os.MkdirAll(filepath.Join(remote, "sub"), 0o755)
	files := map[string]string{".pcs-root": "x", "kept.txt": "downloaded", "cloud.txt": "cloud only",
		filepath.Join("sub", "deep.txt"): "deep cloud only", filepath.Join("sub", "kept2.txt"): "downloaded too"}
	for n, c := range files {
		os.WriteFile(filepath.Join(remote, n), []byte(c), 0o600)
	}
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Cache-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Cache-Pass\r\n"), 0o600)
	w := &Worker{Root: Root{Name: "fx", Remote: "fx:", Local: filepath.Join(dir, "root")},
		Bin: bin, Config: conf, StateDir: filepath.Join(dir, "state"), LogDir: dir, PasswordCommand: []string{helper}}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			cancel()
			cmd.Wait()
			w.Unregister(context.Background())
		}
	})
	deadline := time.Now().Add(30 * time.Second)
	for {
		st, err := w.Status(context.Background())
		if err == nil && st.TrackedFiles == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("engine not ready: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, n := range []string{"kept.txt", filepath.Join("sub", "kept2.txt")} {
		if _, err := os.ReadFile(filepath.Join(w.Local, n)); err != nil { // download
			t.Fatal(err)
		}
	}

	// The Overview's "used on this PC" counts downloaded files only; reading
	// attributes must not download the cloud-only ones.
	if n, _, err := winfs.UsedBytes(w.Local, nil); err != nil || n != uint64(len("downloaded")+len("downloaded too")) {
		t.Errorf("used bytes with two of four files downloaded: %d %v", n, err)
	}
	if st, _ := w.Status(context.Background()); st.TrackedFiles != 4 {
		t.Errorf("tracked files after measuring: %+v", st)
	}

	cancel()
	cmd.Wait()
	stopped = true
	if err := w.Unregister(context.Background()); err != nil {
		t.Fatal(err)
	}

	for n, want := range map[string]string{"kept.txt": "downloaded", filepath.Join("sub", "kept2.txt"): "downloaded too"} {
		p := filepath.Join(w.Local, n)
		b, err := os.ReadFile(p)
		if err != nil || string(b) != want {
			t.Fatalf("%s after detach: %q %v", n, b, err)
		}
		fi, _ := os.Stat(p)
		if a := fi.Sys().(*syscall.Win32FileAttributeData).FileAttributes; a&(recallOnDataAccess|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
			t.Errorf("%s is still a cloud file (attributes %#x)", n, a)
		}
	}
	for _, n := range []string{"cloud.txt", filepath.Join("sub", "deep.txt")} {
		if _, err := os.Stat(filepath.Join(w.Local, n)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("cloud-only placeholder %s left behind: %v", n, err)
		}
	}
	for n, c := range files {
		if b, err := os.ReadFile(filepath.Join(remote, n)); err != nil || string(b) != c {
			t.Errorf("remote %s changed: %q %v", n, b, err)
		}
	}
	if _, err := os.Stat(w.StateDir); !errors.Is(err, os.ErrNotExist) {
		t.Error("engine state left behind")
	}
}
