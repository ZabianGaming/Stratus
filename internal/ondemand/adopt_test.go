package ondemand

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/rcloneconf"
)

// TestAdoptionKeepsExistingLocalFilesWithoutTransfer (H07 / P2-6): a root
// folder that already holds copies of the remote files becomes an in-sync
// sync root without downloading or uploading those files; a differing file is
// preserved as a conflict copy instead of being overwritten.
func TestAdoptionKeepsExistingLocalFilesWithoutTransfer(t *testing.T) {
	bin := pcsRclone(t)
	dir := t.TempDir()
	remote, local := filepath.Join(dir, "remote"), filepath.Join(dir, "root")
	os.MkdirAll(filepath.Join(remote, "photos"), 0o755)
	os.MkdirAll(filepath.Join(local, "photos"), 0o755)
	os.WriteFile(filepath.Join(remote, ".pcs-root"), []byte("x"), 0o600)
	mt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const n = 60
	data := map[string][]byte{}
	for i := 0; i < n; i++ {
		b := make([]byte, 256<<10)
		rand.Read(b)
		rel := fmt.Sprintf("photos/img%03d.jpg", i)
		data[rel] = b
		for _, base := range []string{remote, local} {
			p := filepath.Join(base, filepath.FromSlash(rel))
			os.WriteFile(p, b, 0o600)
			os.Chtimes(p, mt, mt)
		}
	}
	os.WriteFile(filepath.Join(remote, "notes.txt"), []byte("cloud version"), 0o600)
	os.WriteFile(filepath.Join(local, "notes.txt"), []byte("local version, different"), 0o600)

	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Adopt-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Adopt-Pass\r\n"), 0o600)
	w := &Worker{Root: Root{Name: "adopt", Remote: "fx:", Local: local}, Bin: bin, Config: conf,
		StateDir: filepath.Join(dir, "state"), LogDir: dir, PasswordCommand: []string{helper}}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait(); w.Unregister(context.Background()) }()

	deadline := time.Now().Add(60 * time.Second)
	for {
		st, err := w.Status(context.Background())
		if err == nil && st.TrackedFiles >= n+1 && st.PendingCount == 0 && st.Phase == "idle" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("adoption did not converge: %v %+v", err, st)
		}
		time.Sleep(300 * time.Millisecond)
	}
	t.Logf("adopted %d files in %v", n, time.Since(start).Round(10*time.Millisecond))

	for rel, want := range data {
		p := filepath.Join(local, filepath.FromSlash(rel))
		if dehydrated(t, p) {
			t.Fatalf("%s was dehydrated during adoption", rel)
		}
		got, _ := os.ReadFile(p)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s content changed", rel)
		}
	}
	log, _ := os.ReadFile(filepath.Join(dir, "ondemand-adopt.log"))
	for _, verb := range []string{"ondemand: upload photos/", "ondemand: hydrate photos/", "ondemand: placeholder_update photos/"} {
		if c := strings.Count(string(log), verb); c != 0 {
			t.Errorf("%d %q actions during adoption: identical files were transferred", c, verb)
		}
	}
	if c := strings.Count(string(log), "ondemand: converge photos/"); c != n {
		t.Errorf("expected %d converge (adopt-in-place) actions, log has %d", n, c)
	}
	// Differing file: both versions survive.
	ents, _ := os.ReadDir(local)
	versions := map[string]bool{}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "notes") {
			b, _ := os.ReadFile(filepath.Join(local, e.Name()))
			versions[string(b)] = true
			t.Logf("local %s = %q", e.Name(), b)
		}
	}
	if !versions["cloud version"] || !versions["local version, different"] {
		t.Fatalf("differing file lost a version: %v", versions)
	}
}
