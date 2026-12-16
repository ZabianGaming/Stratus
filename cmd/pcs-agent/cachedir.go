package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/winfs"
)

// The Network Drive's cache folder (ADR-0022). Stratus only ever writes,
// clears or deletes its own folder: the default <home>\vfs\<name>, or
// <chosen>\Stratus cache\<name>.
func netDriveCacheDir(cfg settings, name string) string {
	if cfg.Cache.NetDriveDir == "" {
		return filepath.Join(home(), "vfs", name)
	}
	return filepath.Join(cfg.Cache.NetDriveDir, "Stratus cache", name)
}

// netDriveMountSize is the drive's --vfs-cache-max-size.
func netDriveMountSize(cfg settings) string {
	return fmt.Sprintf("%dM", cfg.netDriveLimit()>>20)
}

// stratusCacheDir reports whether p is a folder Stratus may clear or delete.
func stratusCacheDir(p, name string) bool {
	p = filepath.Clean(p)
	if strings.EqualFold(p, filepath.Join(home(), "vfs", name)) {
		return true
	}
	return strings.EqualFold(filepath.Base(p), name) && strings.EqualFold(filepath.Base(filepath.Dir(p)), "Stratus cache")
}

func pathWithin(child, parent string) bool {
	c, p := strings.ToLower(filepath.Clean(child)), strings.ToLower(filepath.Clean(parent))
	return c == p || strings.HasPrefix(c, strings.TrimSuffix(p, `\`)+`\`)
}

// validateCacheDir checks a chosen cache location for a cache of limit bytes.
// warning is set when it fits the drive but not its free space.
func validateCacheDir(dir string, cfg settings, limit int64) (warning string, err error) {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) {
		return "", errors.New("choose a folder on a drive of this PC (a full path like D:\\Cache)")
	}
	dir = filepath.Clean(dir)
	root := filepath.VolumeName(dir) + `\`
	rp, _ := windows.UTF16PtrFromString(root)
	if t := windows.GetDriveType(rp); t != windows.DRIVE_FIXED {
		return "", fmt.Errorf("%s is not a fixed drive of this PC; network and removable drives cannot hold the cache", root)
	}
	for _, m := range cfg.Mounts {
		if m.Letter != "" && strings.EqualFold(m.Letter+":", filepath.VolumeName(dir)) {
			return "", errors.New("the cache cannot be on the network drive itself")
		}
	}
	var syncs []string
	for _, r := range cfg.Roots {
		syncs = append(syncs, r.Local)
	}
	for _, p := range cfg.Pairs {
		syncs = append(syncs, p.Local)
	}
	for _, s := range syncs {
		if s != "" && (pathWithin(dir, s) || pathWithin(s, dir)) {
			return "", fmt.Errorf("%s overlaps the synced folder %s; choose a folder outside your syncs", dir, s)
		}
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s does not exist", dir)
	}
	probe, err := os.CreateTemp(dir, ".stratus-write-test-*")
	if err != nil {
		return "", fmt.Errorf("Stratus cannot write to %s", dir)
	}
	probe.Close()
	os.Remove(probe.Name())
	free, total, err := winfs.FreeBytes(dir)
	if err == nil {
		if uint64(limit) > total {
			return "", fmt.Errorf("the drive %s is smaller than the cache size", root)
		}
		if uint64(limit) > free {
			warning = fmt.Sprintf("%s has less free space than the cache size; the cache stays smaller until space is freed", root)
		}
	}
	return warning, nil
}

// Markers for changes applied while the drive is stopped (the core restarts).
func cacheClearMarker() string  { return filepath.Join(home(), "cache-clear") }
func cacheOldDirMarker() string { return filepath.Join(home(), "cache-old-dir") }

func requestCacheClear(dir string) error {
	return winfs.WriteFileAtomic(cacheClearMarker(), []byte(dir))
}
func noteOldCacheDir(dir string) error {
	return winfs.WriteFileAtomic(cacheOldDirMarker(), []byte(dir))
}

// applyCacheMarkers runs before the drive mounts on dir: a requested Clear
// cache empties dir, and the folder left by a move is deleted. Only Stratus
// cache folders are ever touched; any other path in a marker is ignored.
func applyCacheMarkers(name, dir string) {
	if b, err := os.ReadFile(cacheClearMarker()); err == nil {
		if p := string(b); stratusCacheDir(p, name) && strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) {
			os.RemoveAll(p)
		}
		os.Remove(cacheClearMarker())
	}
	if b, err := os.ReadFile(cacheOldDirMarker()); err == nil {
		if p := string(b); stratusCacheDir(p, name) && !strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) {
			os.RemoveAll(p)
		}
		os.Remove(cacheOldDirMarker())
	}
}

// netDriveCacheHold is why the drive cannot start with its cache location
// ("" = it can).
func netDriveCacheHold(cfg settings) string {
	if cfg.Cache.NetDriveDir == "" {
		return ""
	}
	if fi, err := os.Stat(cfg.Cache.NetDriveDir); err != nil || !fi.IsDir() {
		return fmt.Sprintf("The cache location %s is not available. Choose another location or reset it to the default.", cfg.Cache.NetDriveDir)
	}
	return ""
}
