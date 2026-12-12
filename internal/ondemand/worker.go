// Package ondemand runs one hybrid/on-demand sync root as a supervised
// pcs-rclone `ondemand` worker (ADR-0002/0003/0006) and talks to it over rclone
// rc bound to loopback with per-launch random credentials passed through the
// environment, never the command line (ADR-0009).
package ondemand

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
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Root is one configured hybrid/on-demand namespace.
type Root struct {
	Name             string `json:"name"`
	Remote           string `json:"remote"` // e.g. "pcs:" or "pcs:Family"
	Local            string `json:"local"`  // sync root folder (never a drive root)
	Letter           string `json:"letter,omitempty"`
	Sentinel         string `json:"sentinel,omitempty"` // default ".pcs-root"
	MaxDelete        int    `json:"max_delete,omitempty"`
	MaxDeletePercent int    `json:"max_delete_percent,omitempty"`
}

type Worker struct {
	Root
	Bin             string
	Config          string
	StateDir        string
	LogDir          string
	PasswordCommand []string

	mu             sync.Mutex
	rcPort         int
	rcUser, rcPass string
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

func quote(parts []string) string {
	out := make([]string, len(parts))
	for i, p := range parts {
		if strings.ContainsAny(p, " \"") {
			p = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
		}
		out[i] = p
	}
	return strings.Join(out, " ")
}

func (w *Worker) rcCreds() (string, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.rcUser, w.rcPass
}

func (w *Worker) sentinel() string {
	if w.Sentinel == "" {
		return ".pcs-root"
	}
	return w.Sentinel
}

// Command builds the engine process for one launch, with a fresh rc port and
// fresh rc credentials.
func (w *Worker) Command(ctx context.Context) *exec.Cmd {
	w.mu.Lock()
	w.rcPort, w.rcUser, w.rcPass = freePort(), "pcs", randHex(24)
	port, user, pass := w.rcPort, w.rcUser, w.rcPass
	w.mu.Unlock()
	args := []string{"--config", w.Config, "--ask-password=false", "--password-command", quote(w.PasswordCommand),
		"ondemand", w.Remote, w.Local, "--state-dir", w.StateDir, "--no-shell",
		"--root-sentinel", w.sentinel(),
		"--rc", "--rc-addr", "127.0.0.1:" + strconv.Itoa(port),
		"--log-file", filepath.Join(w.LogDir, "ondemand-"+w.Name+".log"), "--log-level", "INFO"}
	if w.MaxDelete > 0 {
		args = append(args, "--max-delete", strconv.Itoa(w.MaxDelete))
	}
	if w.MaxDeletePercent > 0 {
		args = append(args, "--max-delete-percent", strconv.Itoa(w.MaxDeletePercent))
	}
	cmd := exec.CommandContext(ctx, w.Bin, args...)
	env := []string{}
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		switch strings.ToUpper(k) {
		case "RCLONE_CONFIG_PASS", "RCLONE_PASSWORD_COMMAND", "RCLONE_CONFIG", "RCLONE_RC_USER", "RCLONE_RC_PASS", "RCLONE_RC_NO_AUTH":
			continue
		}
		env = append(env, e)
	}
	cmd.Env = append(env, "RCLONE_RC_USER="+user, "RCLONE_RC_PASS="+pass)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

func (w *Worker) call(ctx context.Context, method string, params, out any) error {
	w.mu.Lock()
	port, user, pass := w.rcPort, w.rcUser, w.rcPass
	w.mu.Unlock()
	if port == 0 {
		return errors.New("ondemand: worker not started")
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
		return fmt.Errorf("ondemand rc %s: HTTP %d", method, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// DeletesBlocked mirrors the fork's status field (P-03).
type DeletesBlocked struct {
	Local  int    `json:"local"`
	Remote int    `json:"remote"`
	Reason string `json:"reason"`
}

type Status struct {
	Phase          string          `json:"phase"`
	TrackedFiles   int             `json:"tracked_files"`
	TrackedDirs    int             `json:"tracked_dirs"`
	PendingCount   int             `json:"pending_count"`
	LastSync       time.Time       `json:"last_sync"`
	DeletesBlocked *DeletesBlocked `json:"deletes_blocked,omitempty"`
	RecentErrors   []struct {
		Op   string `json:"op"`
		Path string `json:"path"`
	} `json:"recent_errors,omitempty"`
}

// Status returns the live engine snapshot for this root.
func (w *Worker) Status(ctx context.Context) (Status, error) {
	var out struct {
		Roots []Status `json:"roots"`
	}
	if err := w.call(ctx, "ondemand/status", map[string]string{}, &out); err != nil {
		return Status{}, err
	}
	if len(out.Roots) != 1 {
		return Status{}, fmt.Errorf("ondemand: expected 1 root, engine reports %d", len(out.Roots))
	}
	return out.Roots[0], nil
}

// Health is the supervisor's progress check: the engine must answer rc.
func (w *Worker) Health(ctx context.Context) error {
	_, err := w.Status(ctx)
	return err
}

// ApproveDeletes forwards a reviewed approval to the engine.
func (w *Worker) ApproveDeletes(ctx context.Context, local, remote int) error {
	return w.call(ctx, "ondemand/approve-deletes", map[string]int{"local": local, "remote": remote}, nil)
}

// Unregister detaches the sync root (hydrated files stay; nothing remote is
// touched). Used for explicit removal and tests, never on errors.
func (w *Worker) Unregister(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, w.Bin, "ondemand", "unregister", "--force", "--state-dir", w.StateDir, w.Local).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ondemand unregister: %v: %s", err, out)
	}
	return nil
}

// Free dehydrates one clean, synchronized file to reclaim space. The engine
// refuses dirty, open and pinned files; the cloud copy is never touched.
func (w *Worker) Free(ctx context.Context, relPath string) error {
	return w.call(ctx, "ondemand/free", map[string]string{"rel_path": relPath}, nil)
}
