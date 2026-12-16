// Package ondemand runs one hybrid/on-demand sync root as a supervised
// pcs-rclone `ondemand` worker (ADR-0002/0003/0006) and talks to it over rclone
// rc bound to loopback with per-launch random credentials passed through the
// environment, never the command line (ADR-0009).
package ondemand

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pcloudsync/internal/policy"
	"pcloudsync/internal/rcproc"
)

// Root is one configured hybrid/on-demand namespace.
type Root struct {
	Name             string        `json:"name"`
	Remote           string        `json:"remote"` // e.g. "pcs:" or "pcs:Family"
	Local            string        `json:"local"`  // sync root folder (never a drive root)
	Letter           string        `json:"letter,omitempty"`
	Sentinel         string        `json:"sentinel,omitempty"` // default ".pcs-root"
	MaxDelete        int           `json:"max_delete,omitempty"`
	MaxDeletePercent int           `json:"max_delete_percent,omitempty"`
	Policies         []policy.Rule `json:"policies,omitempty"` // per-folder keep/on-demand/online-only/exclude
}

type Worker struct {
	Root
	Bin             string
	Config          string
	StateDir        string
	LogDir          string
	PasswordCommand []string
	WriteGate       bool // hold cloud writes until the agent holds the cross-device lease (fork P-08)

	proc rcproc.Proc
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
	w.proc.Bin, w.proc.Config, w.proc.PasswordCommand = w.Bin, w.Config, w.PasswordCommand
	args := []string{"ondemand", w.Remote, w.Local, "--state-dir", w.StateDir, "--no-shell",
		"--root-sentinel", w.sentinel(),
		"--log-file", filepath.Join(w.LogDir, "ondemand-"+w.Name+".log"), "--log-level", "INFO",
		"--log-file-max-size", "10M", "--log-file-max-backups", "3"}
	if w.MaxDelete > 0 {
		args = append(args, "--max-delete", strconv.Itoa(w.MaxDelete))
	}
	if w.MaxDeletePercent > 0 {
		args = append(args, "--max-delete-percent", strconv.Itoa(w.MaxDeletePercent))
	}
	if w.WriteGate {
		args = append(args, "--write-gate")
	}
	args = append(args, policy.ExcludeArgs(w.Policies)...)
	return w.proc.Command(ctx, args...)
}

func (w *Worker) call(ctx context.Context, method string, params, out any) error {
	return w.proc.Call(ctx, "ondemand/"+strings.TrimPrefix(method, "ondemand/"), params, out)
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
	WriteGate      string          `json:"write_gate,omitempty"` // fork P-08: "open"/"closed" when enabled
	WritesWaiting  int             `json:"writes_waiting"`
	HydratedBytes  int64           `json:"hydrated_bytes"` // fork P-11: downloaded since the engine started
	Active         []struct {
		Operation string `json:"operation"`
	} `json:"active,omitempty"`
	RecentErrors []struct {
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

// SetWriteGate opens or closes the engine's cross-device write gate (fork P-08).
func (w *Worker) SetWriteGate(ctx context.Context, open bool) error {
	return w.call(ctx, "ondemand/write-gate", map[string]bool{"open": open}, nil)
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
