package rcloneconf

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rcloneBin returns the pinned rclone binary used by the integration tests.
func rcloneBin(t *testing.T) string {
	t.Helper()
	p := os.Getenv("PCS_RCLONE")
	if p == "" {
		p, _ = filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	}
	if _, err := os.Stat(p); err != nil {
		t.Skip("rclone binary not available: set PCS_RCLONE")
	}
	return p
}

func passwordCmd(t *testing.T, dir, pw string) string {
	t.Helper()
	p := filepath.Join(dir, "pw.cmd")
	if err := os.WriteFile(p, []byte("@echo off\r\necho "+pw+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// No secrets: the fixture remote is a local-type remote.
const fixturePlain = "[fx]\ntype = alias\nremote = C:\\nonexistent\n"

func TestRcloneReadsOurEncryption(t *testing.T) {
	bin := rcloneBin(t)
	dir := t.TempDir()
	enc, err := Encrypt([]byte(fixturePlain), "Interop-Pass_1")
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	out, err := exec.Command(bin, "listremotes", "--config", conf, "--ask-password=false",
		"--password-command", passwordCmd(t, dir, "Interop-Pass_1")).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "fx:" {
		t.Fatalf("rclone could not read our config: %v %s", err, out)
	}
}

func TestWeReadRcloneEncryption(t *testing.T) {
	bin := rcloneBin(t)
	dir := t.TempDir()
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, []byte(fixturePlain), 0o600)
	cmd := exec.Command(bin, "config", "encryption", "set", "--config", conf, "--ask-password=false",
		"--password-command", passwordCmd(t, dir, "Interop-Pass_2"))
	cmd.Env = append(os.Environ(), "RCLONE_PASSWORD_CHANGE=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rclone encryption set: %v %s", err, out)
	}
	data, _ := os.ReadFile(conf)
	plain, err := Decrypt(data, "Interop-Pass_2")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(plain)
	if err != nil || s["fx"]["type"] != "alias" {
		t.Fatalf("unexpected content: %v %#v", err, s)
	}
}
