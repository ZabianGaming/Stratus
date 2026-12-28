// Package rcproc launches rclone processes with the agent's config wiring and
// an rc server bound to loopback, authenticated with per-launch random
// credentials passed through the environment (never the command line, never
// --rc-no-auth; ADR-0009), and calls that rc server.
package rcproc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Proc holds the rc endpoint of the current launch.
type Proc struct {
	Bin             string
	Config          string
	PasswordCommand []string

	mu         sync.Mutex
	port       int
	user, pass string
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// Quote renders rclone's SpaceSepList (CSV-style quoting).
func Quote(parts []string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		if strings.ContainsAny(p, " \"") {
			p = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
		}
		out[i] = p
	}
	return strings.Join(out, " ")
}

// Creds returns the current launch's rc user and password (tests only).
func (p *Proc) Creds() (string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.user, p.pass
}

// SetPass overrides the rc password (tests only).
func (p *Proc) SetPass(pass string) {
	p.mu.Lock()
	p.pass = pass
	p.mu.Unlock()
}

var strippedEnv = map[string]bool{"RCLONE_CONFIG_PASS": true, "RCLONE_PASSWORD_COMMAND": true, "RCLONE_CONFIG": true,
	"RCLONE_RC_USER": true, "RCLONE_RC_PASS": true, "RCLONE_RC_NO_AUTH": true, "RCLONE_PASSWORD_CHANGE": true}

// Command builds `rclone <config wiring> <args...> --rc --rc-addr 127.0.0.1:<new port>`
// with fresh rc credentials in the environment.
func (p *Proc) Command(ctx context.Context, args ...string) *exec.Cmd {
	p.mu.Lock()
	p.port, p.user, p.pass = freePort(), "pcs", randHex(24)
	port, user, pass := p.port, p.user, p.pass
	p.mu.Unlock()
	full := append([]string{"--config", p.Config, "--ask-password=false", "--password-command", Quote(p.PasswordCommand)}, args...)
	full = append(full, "--rc", "--rc-addr", "127.0.0.1:"+strconv.Itoa(port))
	cmd := exec.CommandContext(ctx, p.Bin, full...)
	var env []string
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if !strippedEnv[strings.ToUpper(k)] {
			env = append(env, e)
		}
	}
	cmd.Env = append(env, "RCLONE_RC_USER="+user, "RCLONE_RC_PASS="+pass)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return cmd
}

// StatusError is an rc answer other than 200 (404: the call does not exist).
type StatusError struct {
	Method string
	Status int
}

func (e *StatusError) Error() string { return fmt.Sprintf("rc %s: HTTP %d", e.Method, e.Status) }

// Call posts one rc request to the current launch.
func (p *Proc) Call(ctx context.Context, method string, params, out any) error {
	p.mu.Lock()
	port, user, pass := p.port, p.user, p.pass
	p.mu.Unlock()
	if port == 0 {
		return errors.New("rcproc: not started")
	}
	if params == nil {
		params = map[string]string{}
	}
	body, _ := json.Marshal(params)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:"+strconv.Itoa(port)+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(user, pass)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &StatusError{method, resp.StatusCode}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
