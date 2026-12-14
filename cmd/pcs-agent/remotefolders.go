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
