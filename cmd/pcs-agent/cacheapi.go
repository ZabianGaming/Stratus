package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pcloudsync/internal/winfs"
)

// cacheAPI serves the dashboard's Cache section (ADR-0022): cache-status,
// cache-save and cache-clear.
type cacheAPI struct {
	cleaner *cacheCleaner
	nd      *netDrive
	rec     journalRecorder
}

const unuploadedMessage = "Files written to the network drive are still waiting to upload. Turn the drive on and let them finish uploading first."

func netDriveOn(cfg settings) bool {
	for _, m := range cfg.Mounts {
		if m.Name == netDriveName {
			return true
		}
	}
	return false
}

// cacheProblems lists what is wrong with cfg's cache settings.
func cacheProblems(cfg settings) []string {
	var out []string
	for _, mb := range []*int{cfg.Cache.NetDriveMaxMB, cfg.Cache.CloudFilesMaxMB, cfg.Cache.NetDriveHeaderMB} {
		if mb != nil && *mb < minCacheMB {
			out = append(out, fmt.Sprintf("the cache size must be at least %d MB", minCacheMB))
			break
		}
	}
	// A saved location is only checked when it changes: an unplugged cache
	// drive holds the network drive (at start), not every other setting.
	if d := cfg.Cache.NetDriveDir; d != "" && !strings.EqualFold(filepath.Clean(d), filepath.Clean(loadSettings().Cache.NetDriveDir)) {
		if _, err := validateCacheDir(d, cfg, cfg.netDriveLimit(), true); err != nil {
			out = append(out, "cache location: "+err.Error())
		}
	} else if cfg.Cache.NetDriveMaxMB != nil {
		if _, total, err := winfs.FreeBytes(home()); err == nil && uint64(cfg.netDriveLimit()) > total {
			out = append(out, "the cache size is larger than the drive that holds it")
		}
	}
	return out
}

func (a *cacheAPI) status(ctx context.Context) (any, error) {
	cfg := loadSettings()
	dir := netDriveCacheDir(cfg, netDriveName)
	nd := map[string]any{"enabled": netDriveOn(cfg), "limit": cfg.netDriveLimit(), "dir": cfg.Cache.NetDriveDir,
		"path": dir, "default_dir": filepath.Join(home(), "vfs", netDriveName), "pending_change": a.nd.waitingCache() != nil}
	used := int64(-1)
	if w := a.nd.rr.mountWorker(netDriveName); w != nil {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if n, err := w.CacheUsed(cctx); err == nil {
			used = n
		}
		cancel()
	}
	if used < 0 {
		b, _, _ := winfs.UsedBytes(dir, nil)
		used = int64(b)
	}
	nd["used"] = used
	headers := map[string]any{"limit": int64(cfg.headerLimitMB()) << 20, "fill": cfg.headerFill()}
	if w := a.nd.rr.mountWorker(netDriveName); w != nil {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if hs, err := w.HeaderStats(cctx); err == nil {
			for k, v := range hs {
				headers[k] = v
			}
			headers["limit"] = int64(cfg.headerLimitMB()) << 20
		}
		cancel()
	}
	nd["headers"] = headers
	if cfg.Cache.NetDriveDir != "" {
		if w, err := validateCacheDir(cfg.Cache.NetDriveDir, cfg, cfg.netDriveLimit(), false); err == nil && w != "" {
			nd["warning"] = w
		}
	}
	a.cleaner.mu.Lock()
	limit := a.cleaner.limit
	a.cleaner.mu.Unlock()
	cf := map[string]any{"limit": limit, "last": a.cleaner.Last(), "folders": len(cfg.Roots)}
	return map[string]any{"netdrive": nd, "cloudfiles": cf}, nil
}

func (a *cacheAPI) save(raw json.RawMessage) (any, error) {
	var req struct {
		NetDriveMaxMB   *int    `json:"netdrive_max_mb"`
		NetDriveDir     *string `json:"netdrive_dir"`
		CloudFilesMaxMB *int    `json:"cloudfiles_max_mb"`
		HeaderMB        *int    `json:"netdrive_header_mb"`
		HeaderFill      *bool   `json:"netdrive_header_fill"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, fmt.Errorf("cache settings: %w", err)
	}
	cfg := loadSettings()
	cur := cfg.Cache
	next := cur
	if req.NetDriveMaxMB != nil {
		v := *req.NetDriveMaxMB
		next.NetDriveMaxMB = &v
	}
	if req.NetDriveDir != nil {
		next.NetDriveDir = strings.TrimSpace(*req.NetDriveDir)
	}
	if req.CloudFilesMaxMB != nil {
		v := *req.CloudFilesMaxMB
		next.CloudFilesMaxMB = &v
	}
	if req.HeaderMB != nil {
		v := *req.HeaderMB
		next.NetDriveHeaderMB = &v
	}
	if req.HeaderFill != nil {
		v := *req.HeaderFill
		next.NetDriveHeaderFill = &v
	}
	check := cfg
	check.Cache = next
	if p := cacheProblems(check); len(p) > 0 {
		return nil, errors.New(strings.Join(p, "; "))
	}
	oldDir := netDriveCacheDir(cfg, netDriveName)
	dirChanged := !strings.EqualFold(netDriveCacheDir(check, netDriveName), oldDir)
	netChanged := check.netDriveLimit() != cfg.netDriveLimit() || dirChanged ||
		check.headerLimitMB() != cfg.headerLimitMB() || check.headerFill() != cfg.headerFill()
	if dirChanged {
		if _, running, _ := a.nd.uploadsPending(cfg); !running && cacheHasUnuploaded(oldDir) {
			return nil, errors.New(unuploadedMessage)
		}
	}
	if netChanged && netDriveOn(cfg) {
		// The Cloud Files limit applies at once; the drive's part restarts it.
		if req.CloudFilesMaxMB != nil {
			now := cur
			now.CloudFilesMaxMB = next.CloudFilesMaxMB
			if err := writeSettingsKey("cache", now); err != nil {
				return nil, err
			}
			a.cleaner.SetLimit(check.cloudFilesLimit())
		}
		deferred, err := a.nd.cacheChange(cfg, next)
		if err != nil {
			return nil, err
		}
		return map[string]any{"deferred": deferred}, nil
	}
	if netChanged && cur.NetDriveDir != next.NetDriveDir {
		if err := noteOldCacheDir(netDriveCacheDir(cfg, netDriveName)); err != nil {
			return nil, err
		}
	}
	if err := writeSettingsKey("cache", next); err != nil {
		return nil, err
	}
	a.cleaner.SetLimit(check.cloudFilesLimit())
	a.rec.Record("cache-settings-saved", "", "")
	return map[string]any{"deferred": false}, nil
}

func (a *cacheAPI) clear(ctx context.Context, raw json.RawMessage) (any, error) {
	var req struct {
		Target  string `json:"target"`
		Confirm bool   `json:"confirm"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	if !req.Confirm {
		return nil, errors.New("clearing the cache must be confirmed")
	}
	switch req.Target {
	case "cloudfiles":
		return a.cleaner.Clear(ctx)
	case "netdrive":
		cfg := loadSettings()
		dir := netDriveCacheDir(cfg, netDriveName)
		p, running, err := a.nd.uploadsPending(cfg)
		if running && (err != nil || p > 0) {
			return nil, errors.New("Files on the network drive are still uploading. Clear cache when they finish.")
		}
		if !netDriveOn(cfg) || !running {
			if cacheHasUnuploaded(dir) {
				return nil, errors.New(unuploadedMessage)
			}
			if stratusCacheDir(dir, netDriveName) {
				os.RemoveAll(dir)
			}
			a.rec.Record("cache-cleared", netDriveName, "")
			return map[string]any{"cleared": true}, nil
		}
		if err := requestCacheClear(dir); err != nil {
			return nil, err
		}
		a.rec.Record("cache-cleared", netDriveName, "the network drive restarts to clear its cache")
		go func() { time.Sleep(300 * time.Millisecond); a.nd.restart() }()
		return map[string]any{"restarting": true}, nil
	}
	return nil, fmt.Errorf("unknown cache %q", req.Target)
}

// writeSettingsKey rewrites one top-level key of settings.json without a
// restart (for settings the agent applies live). The result must pass the
// same checks as a dashboard save; the previous file is kept as .bak.
func writeSettingsKey(key string, v any) error {
	path := filepath.Join(home(), "settings.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return errors.New("set up Stratus first (sign in and add a sync)")
	}
	var cur map[string]any
	if err := json.Unmarshal(b, &cur); err != nil {
		return fmt.Errorf("settings.json is unreadable: %w", err)
	}
	cur[key] = v
	raw, _ := json.MarshalIndent(cur, "", "  ")
	var cfg settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	if chk := checkSettings(cfg); chk["ok"] != true {
		out, _ := json.Marshal(chk)
		return errors.New("settings rejected: " + string(out))
	}
	if err := winfs.WriteFileAtomic(path+".bak", b); err != nil {
		return err
	}
	return winfs.WriteFileAtomic(path, raw)
}
