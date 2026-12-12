package creds

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const conf1 = "[pcs]\ntype = pcloud\nhostname = api.pcloud.com\ntoken = {\"access_token\":\"TOKEN-ONE\"}\n"
const conf2 = "[pcs]\ntype = pcloud\nhostname = api.pcloud.com\ntoken = {\"access_token\":\"TOKEN-TWO\"}\n"

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "agent"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	return s
}

func assertNoPlaintext(t *testing.T, dir string, needles ...string) {
	t.Helper()
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		for _, n := range needles {
			if strings.Contains(string(b), n) {
				t.Errorf("%s contains plaintext %q", p, n)
			}
		}
		return nil
	})
}

func TestSaveLoadRoundTripNeverStoresPlaintext(t *testing.T) {
	s := newStore(t)
	if err := s.Save([]byte(conf1)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || string(got) != conf1 {
		t.Fatalf("load: %v %q", err, got)
	}
	pw, _ := s.Password()
	assertNoPlaintext(t, s.Dir(), "TOKEN-ONE", pw)
}

func TestInitRefusesToReplaceExistingKey(t *testing.T) {
	s := newStore(t)
	if err := s.Init(); !errors.Is(err, ErrAlreadyInitialized) {
		t.Fatalf("second Init: %v", err)
	}
}

func TestLoadWithoutConfigIsNotConfigured(t *testing.T) {
	s := newStore(t)
	if _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

func TestCorruptConfigRecoversFromBackupAndRestoresIt(t *testing.T) {
	s := newStore(t)
	s.Save([]byte(conf1))
	s.Save([]byte(conf2)) // conf1 is now the newest backup
	os.WriteFile(s.ConfigPath(), []byte("RCLONE_ENCRYPT_V0:\ngarbage"), 0o600)

	got, err := s.Load()
	if !errors.Is(err, ErrRecoveredFromBackup) {
		t.Fatalf("expected recovery warning, got %v", err)
	}
	if string(got) != conf1 {
		t.Fatalf("recovered wrong content: %q", got)
	}
	again, err := s.Load()
	if err != nil || string(again) != conf1 {
		t.Fatalf("restored config not loadable: %v", err)
	}
	// The corrupt file is kept for diagnosis, never silently discarded.
	if _, err := os.Stat(s.ConfigPath() + ".corrupt"); err != nil {
		t.Fatalf("corrupt copy not preserved: %v", err)
	}
}

func TestAllCopiesCorruptFailsClosedAndTouchesNothing(t *testing.T) {
	s := newStore(t)
	s.Save([]byte(conf1))
	for _, p := range []string{s.ConfigPath(), s.ConfigPath() + ".bak1", s.ConfigPath() + ".bak2"} {
		os.WriteFile(p, []byte("RCLONE_ENCRYPT_V0:\ngarbage"), 0o600)
	}
	if _, err := s.Load(); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("got %v", err)
	}
	b, _ := os.ReadFile(s.ConfigPath())
	if string(b) != "RCLONE_ENCRYPT_V0:\ngarbage" {
		t.Fatal("config was modified while failing closed")
	}
}

func TestSaveDoesNotRotateCorruptConfigIntoBackups(t *testing.T) {
	s := newStore(t)
	s.Save([]byte(conf1))
	s.Save([]byte(conf1)) // bak1 = conf1
	os.WriteFile(s.ConfigPath(), []byte("junk"), 0o600)
	if err := s.Save([]byte(conf2)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.ConfigPath() + ".bak1")
	if string(b) == "junk" {
		t.Fatal("corrupt config rotated into backups")
	}
}

func TestSaveRejectsUnparseableConfig(t *testing.T) {
	s := newStore(t)
	if err := s.Save([]byte("token = orphan\n")); err == nil {
		t.Fatal("unparseable config saved")
	}
}

func TestMissingKeyIsNotConfiguredAndConfigUntouched(t *testing.T) {
	s := newStore(t)
	s.Save([]byte(conf1))
	before, _ := os.ReadFile(s.ConfigPath())
	os.Remove(filepath.Join(s.Dir(), keyFile))
	if _, err := s.Load(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(s.ConfigPath())
	if string(before) != string(after) {
		t.Fatal("config modified")
	}
}

func TestImportPlaintextConfigLeavesSourceInPlace(t *testing.T) {
	s := newStore(t)
	src := filepath.Join(t.TempDir(), "plain.conf")
	os.WriteFile(src, []byte(conf1), 0o600)
	if err := s.Import(src); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("import removed its source")
	}
	got, _ := s.Load()
	if string(got) != conf1 {
		t.Fatal("imported content differs")
	}
}

func TestLogoutRemovesCredentialsOnlyWhenExplicit(t *testing.T) {
	s := newStore(t)
	s.Save([]byte(conf1))
	s.Save([]byte(conf2))
	if err := s.Logout(); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(s.Dir())
	if len(ents) != 0 {
		t.Fatalf("logout left files: %v", ents)
	}
}

func TestSetRemoteMergesOneSection(t *testing.T) {
	s := newStore(t)
	if err := s.SetRemote("pcs", map[string]string{"type": "pcloud", "token": `{"access_token":"A"}`, "hostname": "eapi.pcloud.com"}); err != nil {
		t.Fatal(err)
	}
	s.Save(append(mustLoad(t, s), []byte("\n[other]\ntype = alias\nremote = C:/x\n")...))
	if err := s.SetRemote("pcs", map[string]string{"type": "pcloud", "token": `{"access_token":"B"}`, "hostname": "api.pcloud.com"}); err != nil {
		t.Fatal(err)
	}
	pcs, _ := s.Remote("pcs")
	other, err := s.Remote("other")
	if err != nil || other["type"] != "alias" {
		t.Fatalf("other section lost: %v %v", other, err)
	}
	if pcs["token"] != `{"access_token":"B"}` || pcs["hostname"] != "api.pcloud.com" {
		t.Fatalf("pcs not replaced: %v", pcs)
	}
}

func TestSetRemoteOnEmptyStore(t *testing.T) {
	s := newStore(t)
	if err := s.SetRemote("pcs", map[string]string{"type": "pcloud"}); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Remote("pcs"); err != nil || r["type"] != "pcloud" {
		t.Fatalf("%v %v", r, err)
	}
}

func mustLoad(t *testing.T, s *Store) []byte {
	t.Helper()
	b, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	return b
}
