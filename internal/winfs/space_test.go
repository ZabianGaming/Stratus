//go:build windows

package winfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreeBytesMeasuresNearestExistingParent(t *testing.T) {
	dir := t.TempDir()
	free, total, err := FreeBytes(filepath.Join(dir, "not", "yet", "created"))
	if err != nil || free == 0 || total < free {
		t.Fatalf("free %d total %d err %v", free, total, err)
	}
}

func TestUsedBytesCountsLocalFiles(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755)
	os.WriteFile(filepath.Join(dir, "x.bin"), make([]byte, 1000), 0o600)
	os.WriteFile(filepath.Join(dir, "a", "b", "y.bin"), make([]byte, 24), 0o600)
	n, files, err := UsedBytes(dir, nil)
	if err != nil || n != 1024 || files != 2 {
		t.Fatalf("used %d in %d files, %v", n, files, err)
	}
	if n, _, _ := UsedBytes(dir, func() bool { return true }); n != 0 {
		t.Fatalf("stopped walk still counted %d", n)
	}
}
