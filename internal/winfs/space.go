//go:build windows

package winfs

import (
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// FreeBytes returns the bytes available to this user on the volume that holds
// path. path need not exist yet (a sync's folder before its first run): the
// nearest existing parent is measured.
func FreeBytes(path string) (free, total uint64, err error) {
	p := filepath.Clean(path)
	for {
		if _, serr := os.Stat(p); serr == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return 0, 0, err
	}
	var avail, all, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &avail, &all, &totalFree); err != nil {
		return 0, 0, err
	}
	return avail, all, nil
}

// cloudOnly are the attributes of a Cloud Files placeholder whose data is not
// on this PC (RECALL_ON_DATA_ACCESS, RECALL_ON_OPEN, OFFLINE).
const cloudOnly = 0x00400000 | 0x00040000 | 0x00001000

// UsedBytes sums the sizes of the files under dir whose data is stored on this
// PC. Cloud-only placeholders count as zero, and reading attributes never
// downloads them. Links and junctions are not followed. stop, if it returns
// true, ends the walk early (the agent is shutting down).
func UsedBytes(dir string, stop func() bool) (bytes uint64, files int, err error) {
	err = filepath.WalkDir(dir, func(_ string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil // unreadable entries are skipped, not fatal
		}
		if stop != nil && stop() {
			return filepath.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		fi, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		if a, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && a.FileAttributes&cloudOnly != 0 {
			return nil
		}
		if fi.Mode().IsRegular() || fi.Mode()&os.ModeIrregular != 0 {
			bytes += uint64(fi.Size())
			files++
		}
		return nil
	})
	return bytes, files, err
}
