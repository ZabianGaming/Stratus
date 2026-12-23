package cache

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	attrPinned = 0x00080000
	// cloudOnly: the data is not on this PC (RECALL_ON_DATA_ACCESS,
	// RECALL_ON_OPEN, OFFLINE), as internal/winfs.UsedBytes.
	cloudOnly = 0x00400000 | 0x00040000 | 0x00001000
)

// Scan lists the downloaded files of one Cloud Files folder from local file
// information only (nothing is downloaded or sent). Pinned files count in
// Pinned. The root sentinel and *.partial files are skipped. stop, if it
// returns true, ends the walk early.
func Scan(rootName, dir string, stop func() bool) (Usage, error) {
	var u Usage
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil // unreadable entries are skipped
		}
		if stop != nil && stop() {
			return filepath.SkipAll
		}
		if d.IsDir() || d.Name() == ".pcs-root" || strings.HasSuffix(d.Name(), ".partial") {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !(fi.Mode().IsRegular() || fi.Mode()&os.ModeIrregular != 0) {
			return nil
		}
		a, ok := fi.Sys().(*syscall.Win32FileAttributeData)
		if !ok || a.FileAttributes&cloudOnly != 0 {
			return nil
		}
		if a.FileAttributes&attrPinned != 0 {
			u.Pinned += fi.Size()
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		u.Downloaded += fi.Size()
		u.Files = append(u.Files, File{Root: rootName, Rel: filepath.ToSlash(rel), Size: fi.Size(),
			LastAccess: time.Unix(0, a.LastAccessTime.Nanoseconds())})
		return nil
	})
	return u, err
}
