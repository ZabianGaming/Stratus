// Package mount runs the optional cloud-only drive (ADR-0002, P2-7): upstream
// `rclone mount` over WinFsp on its own drive letter, separate from the
// device's main namespace. Nothing durable lives on disk except the bounded
// VFS cache, whose dirty files survive a crash and upload on restart (Phase 0
// R03). Runs on the fork build (pcs-rclone `mount`, stable file IDs, ADR-0023)
// or the official rclone; both take the same arguments.
package mount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"pcloudsync/internal/rcproc"
)

type Mount struct {
	Name         string `json:"name"`
	Remote       string `json:"remote"`
	Letter       string `json:"letter"`
	CacheMaxSize string `json:"cache_max_size,omitempty"` // rclone size suffix; the network drive's comes from the cache settings (ADR-0022)
}

// VolumeName labels Stratus's own network drive, so its detection of other
// pCloud drives (ADR-0019) can tell it apart.
const VolumeName = "pCloud (Stratus)"

// Validate refuses names, remotes and letters that cannot work. P is allowed
// (the official app's default): the agent takes it only when the official app
// is not running and no other pCloud drive is mounted (ADR-0019). Letters A–C
// are never taken; availability is checked at start.
func (m Mount) Validate() error {
	l := strings.ToUpper(m.Letter)
	switch {
	case m.Name == "" || m.Remote == "":
		return errors.New("mount: name and remote are required")
	case len(l) != 1 || l[0] < 'D' || l[0] > 'Z':
		return fmt.Errorf("mount: invalid drive letter %q", m.Letter)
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
	// VolumeSerial, when not 0, is the drive's fixed volume serial number:
	// without it WinFsp picks a new one at every mount and Windows treats the
	// drive as a new disk, rereading everything it had learned (ADR-0023).
	VolumeSerial uint32
	// MinFreeSpace, when set (rclone size), stops the cache from filling the
	// disk it is on below this free space.
	MinFreeSpace string
	// Prefetch, when > 0, makes the fork's mount read the start and end of up
	// to this many photos and videos of each folder listed (fork P-13). Only
	// for pcs-rclone: the official rclone does not know the flag.
	Prefetch int
	// IndexPath, when set, mounts the fork's saved index (pcsindex, fork P-14)
	// over the remote, with this index file, and keeps listings without a time
	// limit: the index's feed reports every change. Only for pcs-rclone.
	IndexPath string
	// HeaderCacheDir and HeaderCacheMax (rclone size), when set, keep the start
	// and end of photos and videos (what Explorer reads for details) in a store of
	// their own, fetching only those ranges (fork P-15). Only for pcs-rclone.
	HeaderCacheDir, HeaderCacheMax string
	// HeaderFill stores the start and end of every photo and video of the saved
	// index in the background while the drive is idle (fork P-16).
	HeaderFill bool

	proc rcproc.Proc
}

// IndexRemote is the connection string of the pcsindex wrapper over remote,
// keeping its index in path (single quotes doubled inside values).
func IndexRemote(remote, path string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	return ":pcsindex,remote=" + q(remote) + ",index_path=" + q(path) + ":"
}

func (w *Worker) Command(ctx context.Context) *exec.Cmd {
	w.proc.Bin, w.proc.Config, w.proc.PasswordCommand = w.Bin, w.Config, w.PasswordCommand
	size := w.CacheMaxSize
	if size == "" {
		size = "10G"
	}
	remote, dirCache := w.Remote, "5m"
	if w.IndexPath != "" {
		remote, dirCache = IndexRemote(w.Remote, w.IndexPath), "8760h"
	}
	args := []string{"mount", remote, strings.ToUpper(w.Letter) + ":",
		"--vfs-cache-mode", "full", "--cache-dir", w.CacheDir, "--vfs-cache-max-size", size,
		"--vfs-cache-max-age", "87600h", // no age limit: only the size decides (ADR-0022)
		// The size is checked every 15 s instead of every minute (ADR-0023).
		"--vfs-cache-poll-interval", "15s",
		// Read 1 MB past each read instead of 16 MB: previews read small
		// scattered parts of many files (ADR-0023).
		"--buffer-size", "1M",
		// Check cached files by size and modified time: pCloud's listings have
		// no MD5, so the hash cost one API call per file opened (ADR-0023).
		// The fork's mount marks the hash slow so rclone skips it.
		"--vfs-fast-fingerprint",
		"--dir-cache-time", dirCache, "--poll-interval", "1m", "--exclude", "*.partial",
		"--volname", VolumeName,
		"--log-file", filepath.Join(w.LogDir, "mount-"+w.Name+".log"), "--log-level", "INFO",
		"--log-file-max-size", "10M", "--log-file-max-backups", "3"}
	if w.VolumeSerial != 0 {
		args = append(args, "-o", fmt.Sprintf("VolumeSerialNumber=%x", w.VolumeSerial))
	}
	if w.MinFreeSpace != "" {
		args = append(args, "--vfs-cache-min-free-space", w.MinFreeSpace)
	}
	if w.Prefetch > 0 {
		args = append(args, "--prefetch-media", fmt.Sprint(w.Prefetch))
	}
	if w.HeaderCacheMax != "" && w.HeaderCacheDir != "" {
		args = append(args, "--header-cache-dir", w.HeaderCacheDir, "--header-cache-max-size", w.HeaderCacheMax)
		if w.HeaderFill && w.IndexPath != "" {
			args = append(args, "--header-fill")
		}
	}
	return w.proc.Command(ctx, args...)
}

// Health: the mount's rc must answer and report VFS stats.
func (w *Worker) Health(ctx context.Context) error {
	var out map[string]any
	return w.proc.Call(ctx, "vfs/stats", nil, &out)
}

// CacheUsed is the size of the drive's file cache in bytes (vfs/stats).
func (w *Worker) CacheUsed(ctx context.Context) (int64, error) {
	var out struct {
		DiskCache struct {
			BytesUsed int64 `json:"bytesUsed"`
		} `json:"diskCache"`
	}
	if err := w.proc.Call(ctx, "vfs/stats", nil, &out); err != nil {
		return 0, err
	}
	return out.DiskCache.BytesUsed, nil
}

// HeaderStats is the header store's state and its background fill's progress
// (rc pcs/headers of the fork's mount: on, stored, total, used, paused).
func (w *Worker) HeaderStats(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	if err := w.proc.Call(ctx, "pcs/headers", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SearchQuery and SearchResult are the fork's rc pcs/search (pcsindex Query and
// Result, ADR-0025).
type SearchQuery struct {
	Text    string    `json:"text"`
	Kind    string    `json:"kind,omitempty"`
	MinSize int64     `json:"min_size,omitempty"`
	MaxSize int64     `json:"max_size,omitempty"`
	After   time.Time `json:"after,omitzero"`
	Before  time.Time `json:"before,omitzero"`
}

type SearchHit struct {
	Remote   string    `json:"remote"`
	Folder   bool      `json:"folder,omitempty"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

type SearchResult struct {
	State  string      `json:"state"` // ready, building, none
	Items  []SearchHit `json:"items"`
	Total  int         `json:"total"`
	More   bool        `json:"more"`
	Listed time.Time   `json:"listed"`
}

// SizeRow and Sizes are the fork's rc pcs/sizes (pcsindex SizeRow and Sizes, ADR-0026).
type SizeRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Folder  bool   `json:"folder,omitempty"`
	Size    int64  `json:"size"`
	Files   int    `json:"files,omitempty"`
	Folders int    `json:"folders,omitempty"`
}

type Sizes struct {
	State     string    `json:"state"`
	Gone      bool      `json:"gone"`
	Remote    string    `json:"remote"`
	Total     SizeRow   `json:"total"`
	Items     []SizeRow `json:"items"`
	RestItems int       `json:"rest_items"`
	RestSize  int64     `json:"rest_size"`
}

// DupQuery, DupFile, DupGroup, DupScan and Duplicates are the fork's rc
// pcs/duplicates (the pcsindex types of the same names, ADR-0027).
type DupQuery struct {
	Offset int    `json:"offset"`
	Scan   string `json:"scan,omitempty"` // "", start, stop
}

type DupFile struct {
	ID       string    `json:"id"`
	Remote   string    `json:"remote"`
	Modified time.Time `json:"modified"`
}

type DupGroup struct {
	Size      int64     `json:"size"`
	Extra     int64     `json:"extra"`
	Files     []DupFile `json:"files"`
	MoreFiles int       `json:"more_files"`
}

type DupScan struct {
	Running bool   `json:"running"`
	Checked int    `json:"checked"`
	Skipped int    `json:"skipped"`
	Total   int    `json:"total"`
	Stopped string `json:"stopped"` // "", stopped, limited, login, failed
}

type Duplicates struct {
	State      string     `json:"state"`
	Hashing    bool       `json:"hashing"`
	Scan       DupScan    `json:"scan"`
	Unchecked  int        `json:"unchecked"`
	Unknown    int        `json:"unknown"`
	Groups     []DupGroup `json:"groups"`
	Total      int        `json:"total"`
	ExtraFiles int        `json:"extra_files"`
	ExtraSize  int64      `json:"extra_size"`
}

// ErrNoSearch: the drive runs on an engine that cannot be asked about its index
// (the official rclone).
var ErrNoSearch = errors.New("mount: this engine has no saved index")

// Search finds files in the drive's saved index.
func (w *Worker) Search(ctx context.Context, q SearchQuery) (SearchResult, error) {
	var out SearchResult
	err := w.askIndex(ctx, "pcs/search", q, &out)
	return out, err
}

// Sizes adds up a folder (a pCloud ID, "" for the top) from the drive's saved index.
func (w *Worker) Sizes(ctx context.Context, folder string) (Sizes, error) {
	var out Sizes
	err := w.askIndex(ctx, "pcs/sizes", map[string]string{"folder": folder}, &out)
	return out, err
}

// Duplicates lists files with identical content, and starts or stops the scan that
// confirms them.
func (w *Worker) Duplicates(ctx context.Context, q DupQuery) (Duplicates, error) {
	var out Duplicates
	err := w.askIndex(ctx, "pcs/duplicates", q, &out)
	return out, err
}

func (w *Worker) askIndex(ctx context.Context, method string, in, out any) error {
	err := w.proc.Call(ctx, method, in, out)
	var se *rcproc.StatusError
	if errors.As(err, &se) && se.Status == http.StatusNotFound {
		return ErrNoSearch
	}
	return err
}

// DrivePath is where the drive on letter shows a remote path. WinFsp shows the
// characters Windows does not allow in names as private-use ones (0xF000 + c).
func DrivePath(letter, remote string) string {
	return strings.ToUpper(letter) + `:\` + strings.Map(func(r rune) rune {
		switch {
		case r == '/':
			return '\\'
		case r > 0 && r < 0x20 || strings.ContainsRune(`<>:"\|?*`, r):
			return 0xF000 + r
		}
		return r
	}, remote)
}

// Pending is the number of files the drive still has to upload (written
// through the drive but not yet in pCloud). Turning the drive off waits for 0.
func (w *Worker) Pending(ctx context.Context) (int, error) {
	var out struct {
		DiskCache struct {
			InProgress int `json:"uploadsInProgress"`
			Queued     int `json:"uploadsQueued"`
		} `json:"diskCache"`
	}
	if err := w.proc.Call(ctx, "vfs/stats", nil, &out); err != nil {
		return 0, err
	}
	return out.DiskCache.InProgress + out.DiskCache.Queued, nil
}
