package ondemand

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/rclone/rclone/cmd/ondemand/internal/engine"
	"github.com/rclone/rclone/fs/rc"
)

var (
	activeEnginesMu sync.RWMutex
	activeEngines   = make(map[*engine.Engine]struct{})
)

func registerActiveEngine(eng *engine.Engine) {
	activeEnginesMu.Lock()
	activeEngines[eng] = struct{}{}
	activeEnginesMu.Unlock()
}

func unregisterActiveEngine(eng *engine.Engine) {
	activeEnginesMu.Lock()
	delete(activeEngines, eng)
	activeEnginesMu.Unlock()
}

func init() {
	rc.Add(rc.Call{
		Path:  "ondemand/status",
		Fn:    rcStatus,
		Title: "Show live status of ondemand sync roots.",
		Help: `Returns live in-memory status snapshots for active ondemand sync roots in this process,
or the persisted offline summary from state.db when local_path or state_dir refers to a stopped root.

Parameters:

- local_path - optional local sync root path
- state_dir - optional explicit state directory path
`,
	})
	rc.Add(rc.Call{
		Path:  "ondemand/free",
		Fn:    rcFree,
		Title: "Dehydrate a clean synchronized file in an active ondemand sync root.",
		Help: `Releases local disk bytes for a clean synchronized file without deleting it from the remote.

Parameters:

- rel_path - relative path of the file inside the sync root
- local_path - optional local sync root path (required when multiple roots are active)
- state_dir - optional explicit state directory path
`,
	})
	rc.Add(rc.Call{
		Path:  "ondemand/approve-deletes",
		Fn:    rcApproveDeletes,
		Title: "Approve deletions held for review in an active ondemand sync root (pcs).",
		Help: `Allows the next pass to apply up to the given numbers of deletions, once.
Use the counts reported in ondemand/status deletes_blocked after reviewing them.

Parameters:

- local - maximum local deletions to apply (driven by remote absence)
- remote - maximum remote deletions to apply (driven by local absence)
- local_path - optional local sync root path (required when multiple roots are active)
- state_dir - optional explicit state directory path
`,
	})
	rc.Add(rc.Call{
		Path:  "ondemand/write-gate",
		Fn:    rcWriteGate,
		Title: "Open or close the cross-device write gate of an ondemand sync root (pcs).",
		Help: `With --write-gate the engine makes no remote change until the gate is opened.
The caller opens it only while holding the cross-device lease and closes it
before releasing the lease.

Parameters:

- open - true to allow remote writes, false to hold them
- local_path - optional local sync root path (required when multiple roots are active)
- state_dir - optional explicit state directory path
`,
	})
	rc.Add(rc.Call{
		Path:  "ondemand/hydrate",
		Fn:    rcHydrate,
		Title: "Hydrate a placeholder file in an active ondemand sync root.",
		Help: `Downloads all missing bytes of a placeholder file so it is fully available offline.

Parameters:

- rel_path - relative path of the file inside the sync root
- local_path - optional local sync root path (required when multiple roots are active)
- state_dir - optional explicit state directory path
`,
	})
}

func findActiveEngine(localPath, stateDir string) (*engine.Engine, error) {
	var wantLocal string
	if localPath != "" {
		if canon, err := engine.CanonicalLocalPath(localPath); err == nil {
			wantLocal = canon
		} else {
			wantLocal = filepath.Clean(localPath)
		}
	}
	activeEnginesMu.RLock()
	defer activeEnginesMu.RUnlock()
	if localPath == "" && stateDir == "" {
		if len(activeEngines) == 1 {
			for eng := range activeEngines {
				return eng, nil
			}
		}
		if len(activeEngines) == 0 {
			return nil, errors.New("ondemand: no active sync root")
		}
		return nil, errors.New("ondemand: multiple active sync roots; specify local_path or state_dir")
	}
	for eng := range activeEngines {
		snap := eng.Status()
		if (stateDir != "" && strings.EqualFold(filepath.Clean(snap.StateDir), filepath.Clean(stateDir))) ||
			(wantLocal != "" && strings.EqualFold(filepath.Clean(snap.LocalPath), wantLocal)) {
			return eng, nil
		}
	}
	return nil, fmt.Errorf("ondemand: active sync root not found")
}

func rcFree(ctx context.Context, in rc.Params) (rc.Params, error) {
	relPath, err := in.GetString("rel_path")
	if err != nil {
		return nil, err
	}
	localPath, err := in.GetString("local_path")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}
	stateDir, err := in.GetString("state_dir")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}
	eng, err := findActiveEngine(localPath, stateDir)
	if err != nil {
		return nil, err
	}
	if err := eng.Dehydrate(ctx, relPath); err != nil {
		return nil, err
	}
	return rc.Params{"rel_path": engine.NormalizeRelPath(relPath), "freed": true}, nil
}

func rcHydrate(ctx context.Context, in rc.Params) (rc.Params, error) {
	relPath, err := in.GetString("rel_path")
	if err != nil {
		return nil, err
	}
	localPath, err := in.GetString("local_path")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}
	stateDir, err := in.GetString("state_dir")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}
	eng, err := findActiveEngine(localPath, stateDir)
	if err != nil {
		return nil, err
	}
	if err := eng.Hydrate(ctx, relPath); err != nil {
		return nil, err
	}
	return rc.Params{"rel_path": engine.NormalizeRelPath(relPath), "hydrated": true}, nil
}

func rcStatus(_ context.Context, in rc.Params) (rc.Params, error) {
	localPath, err := in.GetString("local_path")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}
	stateDir, err := in.GetString("state_dir")
	if rc.NotErrParamNotFound(err) {
		return nil, err
	}

	if localPath == "" && stateDir == "" {
		activeEnginesMu.RLock()
		roots := make([]engine.StatusSnapshot, 0, len(activeEngines))
		for eng := range activeEngines {
			roots = append(roots, eng.Status())
		}
		activeEnginesMu.RUnlock()
		return rc.Params{"roots": roots}, nil
	}

	var wantLocal string
	if localPath != "" {
		if canon, cerr := engine.CanonicalLocalPath(localPath); cerr == nil {
			wantLocal = canon
		} else {
			wantLocal = filepath.Clean(localPath)
		}
	}

	activeEnginesMu.RLock()
	for eng := range activeEngines {
		snap := eng.Status()
		if (stateDir != "" && strings.EqualFold(filepath.Clean(snap.StateDir), filepath.Clean(stateDir))) ||
			(wantLocal != "" && strings.EqualFold(filepath.Clean(snap.LocalPath), wantLocal)) {
			activeEnginesMu.RUnlock()
			return rc.Params{"status": snap}, nil
		}
	}
	activeEnginesMu.RUnlock()

	dir := stateDir
	if dir == "" {
		dir, err = engine.DefaultStateDir(localPath)
		if err != nil {
			return nil, err
		}
	}
	snap, err := engine.ReadStatus(dir)
	if err != nil {
		return nil, err
	}
	return rc.Params{"status": snap}, nil
}

func rcApproveDeletes(ctx context.Context, in rc.Params) (rc.Params, error) {
	local, err := in.GetInt64("local")
	if err != nil {
		return nil, err
	}
	remote, err := in.GetInt64("remote")
	if err != nil {
		return nil, err
	}
	if local < 0 || remote < 0 {
		return nil, errors.New("ondemand: approval counts must not be negative")
	}
	localPath, _ := in.GetString("local_path")
	stateDir, _ := in.GetString("state_dir")
	eng, err := findActiveEngine(localPath, stateDir)
	if err != nil {
		return nil, err
	}
	eng.ApproveDeletes(int(local), int(remote))
	return rc.Params{"approved_local": local, "approved_remote": remote}, nil
}

func rcWriteGate(ctx context.Context, in rc.Params) (rc.Params, error) {
	open, err := in.GetBool("open")
	if err != nil {
		return nil, err
	}
	localPath, _ := in.GetString("local_path")
	stateDir, _ := in.GetString("state_dir")
	eng, err := findActiveEngine(localPath, stateDir)
	if err != nil {
		return nil, err
	}
	if err := eng.SetWriteGate(open); err != nil {
		return nil, err
	}
	return rc.Params{"open": open}, nil
}
