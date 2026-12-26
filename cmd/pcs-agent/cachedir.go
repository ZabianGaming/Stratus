package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/winfs"
)

// driveVolumeSerial is the drive's fixed volume serial number: the same for a
// Stratus home and drive name on every start, so Windows sees the same disk
// and keeps what it learned about it (ADR-0023). A test home gets its own.
func driveVolumeSerial(homeDir, name string) uint32 {
	h := fnv.New32a()
	h.Write([]byte("stratus-drive|" + strings.ToLower(strings.TrimRight(filepath.Clean(homeDir), `\/`)) + "|" + name))
	if v := h.Sum32(); v != 0 {
		return v
	}
	return 1
}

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

// finalPath resolves junctions, links and substituted drives to the real
// folder (GetFinalPathNameByHandle); a path that cannot be opened is cleaned.
func finalPath(p string) string {
	p = filepath.Clean(p)
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return p
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || n == 0 || int(n) > len(buf) {
		return p
	}
	out := windows.UTF16ToString(buf[:n])
	out = strings.TrimPrefix(out, `\\?\`)
	if strings.HasPrefix(out, `UNC\`) {
		out = `\\` + out[4:]
	}
	return filepath.Clean(out)
}

// validateCacheDir checks a chosen cache location for a cache of limit bytes.
// warning is set when it fits the drive but not its free space. probe writes
// a test file inside the Stratus cache subfolder (only when saving).
func validateCacheDir(dir string, cfg settings, limit int64, probe bool) (warning string, err error) {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) {
		return "", errors.New("choose a folder on a drive of this PC (a full path like D:\\Cache)")
	}
	dir = filepath.Clean(dir)
	vol := strings.ToUpper(filepath.VolumeName(dir))
	owners := map[string]string{}
	for _, m := range cfg.Mounts {
		owners[strings.ToUpper(m.Letter)+":"] = "the network drive"
	}
	for _, r := range cfg.Roots {
		owners[strings.ToUpper(r.Letter)+":"] = "the sync " + r.Name
	}
	for _, p := range cfg.Pairs {
		owners[strings.ToUpper(p.Letter)+":"] = "the sync " + p.Name
	}
	if o, ok := owners[vol]; ok && vol != ":" {
		return "", fmt.Errorf("%s is the drive letter of %s; choose a folder outside your syncs and the network drive", vol, o)
	}
	real := finalPath(dir)
	root := filepath.VolumeName(real) + `\`
	rp, _ := windows.UTF16PtrFromString(root)
	if t := windows.GetDriveType(rp); t != windows.DRIVE_FIXED {
		return "", fmt.Errorf("%s is not a fixed drive of this PC; network and removable drives cannot hold the cache", root)
	}
	target := filepath.Join(real, "Stratus cache", netDriveName)
	var syncs []string
	for _, r := range cfg.Roots {
		syncs = append(syncs, r.Local)
	}
	for _, p := range cfg.Pairs {
		syncs = append(syncs, p.Local)
	}
	for _, s := range syncs {
		if s == "" {
			continue
		}
		rs := finalPath(s)
		if pathWithin(target, rs) || pathWithin(rs, target) || pathWithin(dir, s) {
			return "", fmt.Errorf("%s is inside the synced folder %s; choose a folder outside your syncs", dir, s)
		}
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s does not exist", dir)
	}
	if probe {
		if err := os.MkdirAll(target, 0o700); err != nil {
			return "", fmt.Errorf("Stratus cannot write to %s", dir)
		}
		f, err := os.CreateTemp(target, ".stratus-write-test-*")
		if err != nil {
			return "", fmt.Errorf("Stratus cannot write to %s", dir)
		}
		f.Close()
		os.Remove(f.Name())
	}
	free, total, err := winfs.FreeBytes(real)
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

// cacheHasUnuploaded reports whether a drive cache folder holds files written
// to the drive that rclone has not uploaded yet ("Dirty" in vfsMeta). An
// entry that cannot be read counts as not uploaded (fail closed).
func cacheHasUnuploaded(dir string) bool {
	found := false
	filepath.WalkDir(filepath.Join(dir, "vfsMeta"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if p == filepath.Join(dir, "vfsMeta") && errors.Is(err, os.ErrNotExist) {
				return filepath.SkipAll
			}
			found = true
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		b, rerr := os.ReadFile(p)
		var meta struct{ Dirty bool }
		if rerr != nil || json.Unmarshal(b, &meta) != nil || meta.Dirty {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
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

// applyCacheMarkers runs before the drive mounts on dir and returns the
// folder to mount on. A requested Clear cache empties dir; the folder left by
// a move is deleted. Only Stratus cache folders are touched, and never while
// they hold files that were not uploaded yet: a cleared folder is then kept,
// and after a move the drive mounts on the old folder (the marker stays) so
// those files upload first.
func applyCacheMarkers(name, dir string) string {
	if b, err := os.ReadFile(cacheClearMarker()); err == nil {
		if p := agentpath.Rebase(string(b)); stratusCacheDir(p, name) && strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) && !cacheHasUnuploaded(p) {
			os.RemoveAll(p)
		}
		os.Remove(cacheClearMarker())
	}
	if b, err := os.ReadFile(cacheOldDirMarker()); err == nil {
		p := agentpath.Rebase(string(b))
		if !stratusCacheDir(p, name) || strings.EqualFold(filepath.Clean(p), filepath.Clean(dir)) {
			os.Remove(cacheOldDirMarker())
			return dir
		}
		if cacheHasUnuploaded(p) {
			return p
		}
		os.RemoveAll(p)
		os.Remove(cacheOldDirMarker())
	}
	return dir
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
