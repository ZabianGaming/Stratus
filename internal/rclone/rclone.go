// Package rclone builds rclone invocations for the agent. Every invocation
// reads the encrypted config through --password-command, so no secret appears
// on a command line or in the environment.
package rclone

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"pcloudsync/internal/auth"
)

type Runner struct {
	Bin             string
	Config          string
	PasswordCommand []string // e.g. [path-to-pcs-agent.exe, "credhelper"]
}

// quoteList renders rclone's SpaceSepList: space separated, CSV-style quoting.
func quoteList(parts []string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		if strings.ContainsAny(p, " \"") {
			p = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
		}
		out[i] = p
	}
	return strings.Join(out, " ")
}

func cleanEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "RCLONE_CONFIG_PASS", "RCLONE_PASSWORD_COMMAND", "RCLONE_CONFIG", "RCLONE_PASSWORD_CHANGE":
			continue
		}
		env = append(env, e)
	}
	return env
}

// Command returns an rclone command with the agent's config wiring prepended.
func (r Runner) Command(ctx context.Context, args ...string) *exec.Cmd {
	base := []string{"--config", r.Config, "--ask-password=false",
		"--password-command", quoteList(r.PasswordCommand)}
	cmd := exec.CommandContext(ctx, r.Bin, append(base, args...)...)
	cmd.Env = cleanEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return cmd
}

// Probe performs a minimal read (one shallow listing) of remote and classifies
// the outcome. host, if set, overrides the pCloud API hostname for this call.
// Retries are disabled: the auth state machine owns retry pacing.
func (r Runner) Probe(ctx context.Context, remote, host string) auth.Result {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := []string{"lsjson", remote, "--max-depth", "1", "--no-modtime", "--no-mimetype",
		"--retries", "1", "--low-level-retries", "1", "--contimeout", "15s", "--timeout", "30s"}
	if host != "" {
		args = append(args, "--pcloud-hostname", host)
	}
	cmd := r.Command(ctx, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr // listing output on stdout is discarded, never logged
	err := cmd.Run()
	if ctx.Err() != nil {
		return auth.Result{Class: auth.Network}
	}
	return auth.Classify(stderr.String(), err != nil)
}
