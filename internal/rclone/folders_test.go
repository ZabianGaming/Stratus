package rclone

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"pcloudsync/internal/rcloneconf"
)

func TestCleanPath(t *testing.T) {
	ok := map[string]string{"": "", "/": "", "/pCloud Sync Test/": "pCloud Sync Test", `a\b`: "a/b", "a/b c/d": "a/b c/d"}
	for in, want := range ok {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"..", "a/../b", "a//b", "./a", "a/ b", "a\x00b", "a/b "} {
		if _, err := CleanPath(in); !errors.Is(err, ErrBadPath) {
			t.Errorf("CleanPath(%q) accepted", in)
		}
	}
}

func TestParseDirsSortsAndHidesAgentFolders(t *testing.T) {
	out := []byte(`[{"Name":"beta","IsDir":true},{"Name":".pcs","IsDir":true},{"Name":"Alpha","IsDir":true},
		{"Name":"file.txt","IsDir":false},{"Name":".pcs-root","IsDir":false}]`)
	got, err := parseDirs(out)
	if err != nil || !reflect.DeepEqual(got, []string{"Alpha", "beta"}) {
		t.Fatalf("got %v %v", got, err)
	}
	if got, _ := parseDirs([]byte("[]")); got == nil || len(got) != 0 {
		t.Fatalf("empty listing should be an empty list, got %#v", got)
	}
}

func TestPlaceMarkerRejectsBadNames(t *testing.T) {
	r := Runner{Bin: "unused"}
	for _, s := range []string{"", "a/b", `a\b`} {
		if err := r.PlaceMarker(context.Background(), "x", "", s); !errors.Is(err, ErrBadPath) {
			t.Errorf("sentinel %q accepted", s)
		}
	}
	if err := r.PlaceMarker(context.Background(), "x", "../up", ".pcs-root"); !errors.Is(err, ErrBadPath) {
		t.Error("escaping path accepted")
	}
}

// Live, sandbox only: list, mark, re-mark (idempotent), refuse a non-empty file.
func TestLiveListDirsAndPlaceMarker(t *testing.T) {
	if os.Getenv("PCS_LIVE") != "1" {
		t.Skip("set PCS_LIVE=1 to run against the pCloud sandbox")
	}
	conf := filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "sandbox", "rclone.conf")
	plain, err := os.ReadFile(conf)
	if err != nil {
		t.Skip("sandbox config not present")
	}
	secs, _ := rcloneconf.Parse(plain)
	if id, err := strconv.ParseUint(secs["pcs-sandbox"]["root_folder_id"], 10, 64); err != nil || id == 0 {
		t.Fatal("sandbox remote is not scoped by root_folder_id; refusing")
	}
	bin, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	r := Runner{Bin: bin, Config: conf, PasswordCommand: []string{"cmd.exe", "/c", "echo", "unused"}}
	cli := func(args ...string) {
		out, err := exec.Command(bin, append([]string{"--config", conf}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	const dir = "picker-test"
	ctx := context.Background()
	cli("mkdir", "pcs-sandbox:"+dir+"/Sub One")
	cli("mkdir", "pcs-sandbox:"+dir+"/other")
	defer exec.Command(bin, "--config", conf, "purge", "pcs-sandbox:"+dir).Run()

	got, err := r.ListDirs(ctx, "pcs-sandbox", "/"+dir+"/")
	if err != nil || !reflect.DeepEqual(got, []string{"other", "Sub One"}) {
		t.Fatalf("ListDirs = %v, %v", got, err)
	}
	if err := r.PlaceMarker(ctx, "pcs-sandbox", dir+"/Sub One", ".pcs-root"); err != nil {
		t.Fatal(err)
	}
	if err := r.PlaceMarker(ctx, "pcs-sandbox", dir+"/Sub One", ".pcs-root"); err != nil {
		t.Fatalf("second PlaceMarker: %v", err)
	}
	src := filepath.Join(t.TempDir(), ".pcs-root")
	os.WriteFile(src, []byte("not a marker"), 0o600)
	cli("copyto", src, "pcs-sandbox:"+dir+"/other/.pcs-root")
	if err := r.PlaceMarker(ctx, "pcs-sandbox", dir+"/other", ".pcs-root"); err == nil {
		t.Fatal("PlaceMarker accepted a non-empty existing file")
	}
	if _, err := r.ListDirs(ctx, "pcs-sandbox", dir+"/missing"); err == nil {
		t.Fatal("listing a missing folder succeeded")
	}
}

// "Create New Folder" in the pCloud folder picker, on a local alias remote.
func TestMakeDirCreatesOnlyNewFolders(t *testing.T) {
	dir := t.TempDir()
	cloud := filepath.Join(dir, "cloud")
	os.MkdirAll(filepath.Join(cloud, "Photos"), 0o755)
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+cloud+"\n"), "Mk-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Mk-Pass\r\n"), 0o600)
	r := Runner{Bin: bin(t), Config: conf, PasswordCommand: []string{helper}}
	ctx := context.Background()

	p, err := r.MakeDir(ctx, "fx", "Photos", "2026")
	if err != nil || p != "Photos/2026" {
		t.Fatalf("MakeDir: %q %v", p, err)
	}
	if fi, err := os.Stat(filepath.Join(cloud, "Photos", "2026")); err != nil || !fi.IsDir() {
		t.Fatalf("folder not created: %v", err)
	}
	if _, err := r.MakeDir(ctx, "fx", "", "photos"); !errors.Is(err, ErrFolderExists) {
		t.Fatalf("existing folder (other case) reused: %v", err)
	}
	for _, bad := range []string{"", "a/b", `a\b`, "..", " x", ".pcs", ".pcs-root", "a:b", "x?"} {
		if _, err := r.MakeDir(ctx, "fx", "", bad); !errors.Is(err, ErrBadPath) {
			t.Errorf("name %q accepted: %v", bad, err)
		}
	}
	if _, err := r.MakeDir(ctx, "fx", "../up", "x"); !errors.Is(err, ErrBadPath) {
		t.Error("escaping parent accepted")
	}
}

func TestSizeTotalsAFolder(t *testing.T) {
	dir := t.TempDir()
	cloud := filepath.Join(dir, "cloud")
	os.MkdirAll(filepath.Join(cloud, "A", "deep"), 0o755)
	os.MkdirAll(filepath.Join(cloud, ".pcs"), 0o755)
	os.WriteFile(filepath.Join(cloud, "A", "x"), make([]byte, 1000), 0o600)
	os.WriteFile(filepath.Join(cloud, "A", "deep", "y"), make([]byte, 24), 0o600)
	os.WriteFile(filepath.Join(cloud, ".pcs", "lease"), make([]byte, 500), 0o600)
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+cloud+"\n"), "Sz-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Sz-Pass\r\n"), 0o600)
	r := Runner{Bin: bin(t), Config: conf, PasswordCommand: []string{helper}}
	if b, n, err := r.Size(context.Background(), "fx", "A", 10); err != nil || b != 1024 || n != 2 {
		t.Fatalf("size of A: %d bytes, %d files, %v", b, n, err)
	}
	if b, _, err := r.Size(context.Background(), "fx", "", 10); err != nil || b != 1024 {
		t.Fatalf("whole remote counted the agent's /.pcs: %d %v", b, err)
	}
}
