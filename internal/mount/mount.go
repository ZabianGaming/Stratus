// Package mount runs the optional cloud-only drive (ADR-0002, P2-7): upstream
// `rclone mount` over WinFsp on its own drive letter, separate from the
// device's main namespace. Nothing durable lives on disk except the bounded
// VFS cache, whose dirty files survive a crash and upload on restart (Phase 0
// R03). Uses the official rclone build (the mount needs cgo/WinFsp).
package mount

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"pcloudsync/internal/rcproc"
)

type Mount struct {
	Name         string `json:"name"`
	Remote       string `json:"remote"`
	Letter       string `json:"letter"`
	CacheMaxSize string `json:"cache_max_size,omitempty"` // rclone size suffix, default 10G
}

// Validate refuses letters that must never be taken: P (official client) and
// C (system). Availability is checked at start.
func (m Mount) Validate() error {
	l := strings.ToUpper(m.Letter)
	switch {
	case m.Name == "" || m.Remote == "":
		return errors.New("mount: name and remote are required")
	case len(l) != 1 || l[0] < 'D' || l[0] > 'Z':
		return fmt.Errorf("mount: invalid drive letter %q", m.Letter)
	case l == "P":
		return errors.New("mount: drive letter P is reserved for the official pCloud client")
	}
	return nil
}

type Worker struct {
	Mount
	Bin             string
	Config          string
	CacheDir        string
	LogDir          string
	PasswordCommand []string

	proc rcproc.Proc
}

func (w *Worker) Command(ctx context.Context) *exec.Cmd {
	w.proc.Bin, w.proc.Config, w.proc.PasswordCommand = w.Bin, w.Config, w.PasswordCommand
	size := w.CacheMaxSize
	if size == "" {
		size = "10G"
	}
	return w.proc.Command(ctx, "mount", w.Remote, strings.ToUpper(w.Letter)+":",
		"--vfs-cache-mode", "full", "--cache-dir", w.CacheDir, "--vfs-cache-max-size", size,
		"--dir-cache-time", "5m", "--poll-interval", "1m", "--exclude", "*.partial",
		"--volname", "pCloud (cloud only)",
		"--log-file", filepath.Join(w.LogDir, "mount-"+w.Name+".log"), "--log-level", "INFO",
		"--log-file-max-size", "10M", "--log-file-max-backups", "3")
}

// Health: the mount's rc must answer and report VFS stats.
func (w *Worker) Health(ctx context.Context) error {
	var out map[string]any
	return w.proc.Call(ctx, "vfs/stats", nil, &out)
}
