//go:build windows

package pcsmount

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/rclone/rclone/backend/local"
	_ "github.com/rclone/rclone/backend/memory"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/object"
	"github.com/rclone/rclone/vfs"
	"github.com/rclone/rclone/vfs/vfscommon"
)

// newTestVFS is a full-cache VFS over a fresh memory remote holding files
// (name -> size), its cache in a temporary folder.
func newTestVFS(t *testing.T, fast bool, files map[string]int) (*vfs.VFS, fs.Fs, string) {
	t.Helper()
	ctx := context.Background()
	cacheDir := t.TempDir()
	old := config.GetCacheDir()
	if err := config.SetCacheDir(cacheDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.SetCacheDir(old) })
	f, err := fs.NewFs(ctx, ":memory:"+strings.ReplaceAll(t.Name(), "/", "_"))
	if err != nil {
		t.Fatal(err)
	}
	for name, size := range files {
		data := bytes.Repeat([]byte{'x'}, size)
		info := object.NewStaticObjectInfo(name, time.Unix(1_700_000_000, 0), int64(size), true, nil, f)
		if _, err := f.Put(ctx, bytes.NewReader(data), info); err != nil {
			t.Fatal(err)
		}
	}
	opt := vfscommon.Opt
	opt.CacheMode = vfscommon.CacheModeFull
	opt.FastFingerprint = fast
	opt.HandleCaching = 0 // close (and save the cache record) at once
	v := vfs.New(ctx, f, &opt)
	t.Cleanup(func() { v.Shutdown(); _ = v.CleanUp() })
	return v, f, cacheDir
}

// With --vfs-fast-fingerprint the drive checks a cached file by size and
// modified time only: pCloud gives no MD5 in listings, so asking for it cost
// one API call per file opened (ADR-0023, docs/test-results/2026-12-18-drive-speed.md).
func TestFastFingerprintsSkipTheHash(t *testing.T) {
	ctx := context.Background()
	v, f, _ := newTestVFS(t, true, map[string]int{"a.jpg": 10})
	o, err := f.NewObject(ctx, "a.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if fp := fs.Fingerprint(ctx, o, true); strings.Count(fp, ",") != 2 {
		t.Fatalf("before: fingerprint %q should include the hash (memory backend is not SlowHash)", fp)
	}
	fastFingerprints(v)
	if fp := fs.Fingerprint(ctx, o, true); strings.Count(fp, ",") != 1 {
		t.Fatalf("after: fingerprint %q, want size and modified time only", fp)
	}
}

func TestFastFingerprintsOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	v, f, _ := newTestVFS(t, false, map[string]int{"a.jpg": 10})
	fastFingerprints(v)
	o, _ := f.NewObject(ctx, "a.jpg")
	if fp := fs.Fingerprint(ctx, o, false); strings.Count(fp, ",") != 2 {
		t.Fatalf("without --vfs-fast-fingerprint the hash must stay: %q", fp)
	}
}

// cachedRanges reads the VFS cache's saved ranges for name.
func cachedRanges(t *testing.T, cacheDir, name string) (rs []struct{ Pos, Size int64 }, found bool) {
	t.Helper()
	_ = filepath.Walk(cacheDir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || info.Name() != name || !strings.Contains(p, "vfsMeta") {
			return nil
		}
		b, _ := os.ReadFile(p)
		var meta struct{ Rs []struct{ Pos, Size int64 } }
		if json.Unmarshal(b, &meta) == nil {
			rs, found = meta.Rs, true
		}
		return nil
	})
	return
}

func covers(rs []struct{ Pos, Size int64 }, pos, size int64) bool {
	for _, r := range rs {
		if r.Pos <= pos && pos+size <= r.Pos+r.Size {
			return true
		}
	}
	return false
}

func readDir(t *testing.T, v *vfs.VFS) vfs.Nodes {
	t.Helper()
	root, err := v.Root()
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := root.ReadDirAll()
	if err != nil {
		t.Fatal(err)
	}
	return nodes
}

// Listing a folder fetches the start and end of its photos and videos in the
// background, several at a time, so Explorer's previews and details find
// them cached; other files are left alone.
func TestPrefetchReadsHeadAndTailOfMediaOnly(t *testing.T) {
	const size = 3 << 20 // larger than the 1 MiB read-ahead, so head and tail are separate
	v, _, cacheDir := newTestVFS(t, true, map[string]int{"a.jpg": size, "b.MP4": size, "c.txt": size})
	p := newPrefetcher(v, 10, 4)
	defer p.stop()
	p.dir("/", readDir(t, v))
	p.drain(t)
	for _, name := range []string{"a.jpg", "b.MP4"} {
		rs, ok := cachedRanges(t, cacheDir, name)
		if !ok || !covers(rs, 0, prefetchBytes) || !covers(rs, size-prefetchBytes, prefetchBytes) {
			t.Errorf("%s: cached ranges %v (found %v), want its first and last %d bytes", name, rs, ok, prefetchBytes)
		}
	}
	if rs, ok := cachedRanges(t, cacheDir, "c.txt"); ok && len(rs) > 0 {
		t.Errorf("c.txt was fetched: %v", rs)
	}
	if n := p.fetched.Load(); n != 2 {
		t.Errorf("fetched %d files, want 2", n)
	}
}

func TestPrefetchCapsSkipsRecentFoldersAndCanBeOff(t *testing.T) {
	files := map[string]int{}
	for _, n := range []string{"1.jpg", "2.jpg", "3.jpg", "4.jpg", "5.jpg"} {
		files[n] = 1000
	}
	v, _, _ := newTestVFS(t, true, files)
	nodes := readDir(t, v)

	p := newPrefetcher(v, 3, 2)
	defer p.stop()
	p.dir("/", nodes)
	p.drain(t)
	if n := p.fetched.Load(); n != 3 {
		t.Fatalf("fetched %d, want the cap of 3 per folder", n)
	}
	p.dir("/", nodes) // Explorer lists the same folder again
	p.drain(t)
	if n := p.fetched.Load(); n != 3 {
		t.Fatalf("fetched %d after a second listing, want no repeat", n)
	}

	if off := newPrefetcher(v, 0, 2); off != nil {
		t.Fatal("a cap of 0 must turn prefetching off")
	}
	var none *prefetcher
	none.dir("/", nodes) // off: listing must not panic
	none.stop()
}

// drain waits until nothing is queued or being fetched (tests).
func (p *prefetcher) drain(t testing.TB) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		p.mu.Lock()
		idle := len(p.queue) == 0 && p.active == 0
		p.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("prefetch did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
