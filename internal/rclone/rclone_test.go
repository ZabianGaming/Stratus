package rclone

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcloudsync/internal/auth"
	"pcloudsync/internal/rcloneconf"
)

func bin(t *testing.T) string {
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

func TestCommandCarriesNoSecretsAndStripsPasswordEnv(t *testing.T) {
	t.Setenv("RCLONE_CONFIG_PASS", "leaked")
	t.Setenv("RCLONE_PASSWORD_COMMAND", "evil")
	r := Runner{Bin: "rclone.exe", Config: `C:\x\rclone.conf`, PasswordCommand: []string{`C:\a b\pcs-agent.exe`, "credhelper"}}
	cmd := r.Command(context.Background(), "lsjson", "pcs:")
	line := strings.Join(cmd.Args, " ")
	for _, want := range []string{"--config", "--password-command", "--ask-password=false", `"C:\a b\pcs-agent.exe" credhelper`} {
		if !strings.Contains(line, want) {
			t.Errorf("args missing %q: %s", want, line)
		}
	}
	for _, e := range cmd.Env {
		if strings.HasPrefix(e, "RCLONE_CONFIG_PASS=") || strings.HasPrefix(e, "RCLONE_PASSWORD_COMMAND=") {
			t.Errorf("environment leaks %s", e)
		}
	}
}

// setup writes an encrypted config with an alias remote and a password helper
// whose path contains a space, like a real per-user install might.
func setup(t *testing.T, target string) Runner {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "with space")
	os.MkdirAll(dir, 0o700)
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+target+"\n"), "Probe-Pass")
	os.WriteFile(filepath.Join(dir, "rclone.conf"), enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Probe-Pass\r\n"), 0o600)
	return Runner{Bin: bin(t), Config: filepath.Join(dir, "rclone.conf"), PasswordCommand: []string{helper}}
}

func TestProbeSucceedsOnReachableRemote(t *testing.T) {
	r := setup(t, t.TempDir())
	res := r.Probe(context.Background(), "fx:", "")
	if res.Class != auth.OK {
		t.Fatalf("probe = %v", res)
	}
}

func TestProbeFailureIsNotAnAuthFailure(t *testing.T) {
	r := setup(t, `C:\definitely\missing\dir`)
	res := r.Probe(context.Background(), "fx:", "")
	if res.Class == auth.OK || res.Class == auth.AuthSuspect {
		t.Fatalf("missing local dir classified as %v", res)
	}
}
