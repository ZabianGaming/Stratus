package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"pcloudsync/internal/rclone"
)

// remoteFolders backs the Setup wizard's "Folder in pCloud" picker. Listing is
// read only; the one write, remote-mark, creates the empty root marker and
// only on an explicit {"confirm":true} from the owner. Requests are
// serialised and listings cached briefly so clicking around cannot turn into
// burst traffic (pCloud blocks bursts).
type remoteFolders struct {
	mu    sync.Mutex
	cache map[string]cachedDirs
	last  time.Time
}

type cachedDirs struct {
	at      time.Time
	folders []string
}

const (
	folderCacheTTL = 30 * time.Second
	folderMinGap   = 400 * time.Millisecond
)

func (f *remoteFolders) runner() (rclone.Runner, string, error) {
	cfg := loadSettings()
	store, err := credStore()
	if err != nil {
		return rclone.Runner{}, "", err
	}
	if _, err := store.Remote(cfg.Remote); err != nil {
		return rclone.Runner{}, "", errors.New("sign in to pCloud first")
	}
	exe, _ := os.Executable()
	return rclone.Runner{Bin: cfg.Rclone, Config: store.ConfigPath(), PasswordCommand: []string{exe, "credhelper"}}, cfg.Remote, nil
}

// pace keeps interactive requests at least folderMinGap apart. Caller holds mu.
func (f *remoteFolders) pace() {
	if d := folderMinGap - time.Since(f.last); d > 0 {
		time.Sleep(d)
	}
	f.last = time.Now()
}

func (f *remoteFolders) list(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Path    string `json:"path"`
		Refresh bool   `json:"refresh"`
	}
	if len(p) > 0 {
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, err
		}
	}
	path, err := rclone.CleanPath(req.Path)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cache == nil {
		f.cache = map[string]cachedDirs{}
	}
	if c, ok := f.cache[path]; ok && !req.Refresh && time.Since(c.at) < folderCacheTTL {
		return map[string]any{"path": path, "folders": c.folders}, nil
	}
	r, remote, err := f.runner()
	if err != nil {
		return nil, err
	}
	f.pace()
	dirs, err := r.ListDirs(ctx, remote, path)
	if err != nil {
		return nil, err
	}
	f.cache[path] = cachedDirs{at: time.Now(), folders: dirs}
	return map[string]any{"path": path, "folders": dirs}, nil
}

func (f *remoteFolders) mark(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Path    string `json:"path"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	if !req.Confirm {
		return nil, errors.New(`remote-mark needs {"confirm":true}`)
	}
	path, err := rclone.CleanPath(req.Path)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r, remote, err := f.runner()
	if err != nil {
		return nil, err
	}
	f.pace()
	if err := r.PlaceMarker(ctx, remote, path, ".pcs-root"); err != nil {
		return nil, err
	}
	return map[string]any{"path": path, "marker": ".pcs-root"}, nil
}

// mkdir backs the picker's "Create New Folder": one new, empty folder, only
// on {"confirm":true}. It never reuses an existing folder.
func (f *remoteFolders) mkdir(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Parent  string `json:"parent"`
		Name    string `json:"name"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	if !req.Confirm {
		return nil, errors.New(`remote-mkdir needs {"confirm":true}`)
	}
	parent, err := rclone.CleanPath(req.Parent)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r, remote, err := f.runner()
	if err != nil {
		return nil, err
	}
	f.pace()
	path, err := r.MakeDir(ctx, remote, parent, req.Name)
	if err != nil {
		return nil, err
	}
	delete(f.cache, parent)
	return map[string]any{"path": path}, nil
}

// Sizes of pCloud folders, for the wizard's "will a full mirror fit" check
// (ADR-0016). Measuring a large folder takes minutes, longer than one IPC
// call, so remote-size starts one measurement in the background and each
// call returns its progress. One at a time, gently paced, cached for 10 min.
type sizeJob struct {
	State string    `json:"state"` // measuring, done, failed
	Path  string    `json:"path"`
	Bytes uint64    `json:"bytes"`
	Files int64     `json:"files"`
	Error string    `json:"error,omitempty"`
	At    time.Time `json:"at"`
}

type remoteSizes struct {
	mu    sync.Mutex
	jobs  map[string]*sizeJob
	busy  bool
	usage *rclone.Usage
	usAt  time.Time
}

const sizeCacheTTL = 10 * time.Minute

func (f *remoteFolders) size(ctx context.Context, rs *remoteSizes, p json.RawMessage) (any, error) {
	var req struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	path, err := rclone.CleanPath(req.Path)
	if err != nil {
		return nil, err
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.jobs == nil {
		rs.jobs = map[string]*sizeJob{}
	}
	if j, ok := rs.jobs[path]; ok && (j.State == "measuring" || time.Since(j.At) < sizeCacheTTL) {
		c := *j
		return c, nil
	}
	if rs.busy {
		return sizeJob{State: "measuring", Path: path, At: time.Now()}, nil // waits its turn; the page asks again
	}
	r, remote, err := f.runner()
	if err != nil {
		return nil, err
	}
	j := &sizeJob{State: "measuring", Path: path, At: time.Now()}
	rs.jobs[path], rs.busy = j, true
	go func() {
		var b uint64
		var n int64
		var err error
		if path == "" { // the whole account: the quota already knows
			var u rclone.Usage
			if u, err = r.About(ctx, remote); err == nil {
				b = u.Used
			}
		} else {
			b, n, err = r.Size(ctx, remote, path, 4)
		}
		rs.mu.Lock()
		defer rs.mu.Unlock()
		rs.busy = false
		j.Bytes, j.Files, j.At = b, n, time.Now()
		j.State = "done"
		if err != nil {
			j.State, j.Error = "failed", err.Error()
		}
	}()
	return *j, nil
}

// accountUsage is the pCloud quota for the Overview, cached for 10 minutes.
func (f *remoteFolders) accountUsage(ctx context.Context, rs *remoteSizes) (any, error) {
	rs.mu.Lock()
	if rs.usage != nil && time.Since(rs.usAt) < sizeCacheTTL {
		u := *rs.usage
		rs.mu.Unlock()
		return u, nil
	}
	rs.mu.Unlock()
	f.mu.Lock()
	r, remote, err := f.runner()
	if err != nil {
		f.mu.Unlock()
		return nil, err
	}
	f.pace()
	f.mu.Unlock()
	u, err := r.About(ctx, remote)
	if err != nil {
		return nil, err
	}
	rs.mu.Lock()
	rs.usage, rs.usAt = &u, time.Now()
	rs.mu.Unlock()
	return u, nil
}
