//go:build windows

package pcsmount

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/rc"
	"github.com/rclone/rclone/vfs"
	"github.com/spf13/cobra"
)

// fastFingerprints makes the VFS cache check a cached file by size and
// modified time only when --vfs-fast-fingerprint is set. rclone skips the
// hash in fast fingerprints only for backends that declare SlowHash; pCloud
// does not, yet its listings carry no MD5, so every first open of a file
// cost a `checksumfile` call: 28 s for Explorer to read the details of 118
// cached photos (fork P-13, ADR-0023). Called before the drive serves.
func fastFingerprints(v *vfs.VFS) {
	if v.Opt.FastFingerprint {
		v.Fs().Features().SlowHash = true
	}
}

// prefetchBytes is how much of the start and the end of a photo or video the
// prefetcher reads: where Windows looks for previews and details (EXIF at
// the start, more metadata at the end). The cache's read-ahead may fetch more.
const prefetchBytes = 64 << 10

// prefetchRecent is how long a folder counts as prefetched: Explorer lists the
// same folder many times while it is open.
const prefetchRecent = 10 * time.Minute

// mediaExt are the files Windows reads for thumbnails and details.
var mediaExt = map[string]bool{}

func init() {
	for _, e := range strings.Fields(`jpg jpeg jpe jfif png gif bmp tif tiff webp heic heif avif
		dng cr2 cr3 nef nrw arw srf sr2 orf rw2 raf pef srw
		mp4 m4v mov avi mkv wmv webm mpg mpeg mts m2ts 3gp 3g2`) {
		mediaExt["."+e] = true
	}
}

// prefetcher reads the start and end of the photos and videos in a folder
// when it is listed, several files at a time, so Explorer's previews and
// details find them in the cache instead of waiting for pCloud one file after
// another (about 1 s each). The newest listed folder goes first. A nil
// prefetcher is off.
type prefetcher struct {
	vfs    *vfs.VFS
	hs     *headerStore // fork P-15: fill the header store instead of reading through the VFS
	max    int          // files per folder
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}

	mu     sync.Mutex
	queue  []string             // file paths, next first
	recent map[string]time.Time // folder -> when it was queued
	active int

	fetched atomic.Int64 // files read (tests, logs)
}

// newPrefetcher starts workers fetching up to max files per folder; max 0 is
// off (nil).
func newPrefetcher(v *vfs.VFS, max, workers int) *prefetcher {
	if max <= 0 || workers <= 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &prefetcher{vfs: v, max: max, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1),
		recent: map[string]time.Time{}}
	for i := 0; i < workers; i++ {
		go p.work()
	}
	return p
}

func (p *prefetcher) stop() {
	if p != nil {
		p.cancel()
	}
}

// dir queues the media files of a listed folder ahead of older folders.
func (p *prefetcher) dir(dirPath string, nodes vfs.Nodes) {
	if p == nil {
		return
	}
	var files []string
	for _, n := range nodes {
		if len(files) == p.max {
			break
		}
		if n.IsFile() && n.Size() > 0 && mediaExt[strings.ToLower(path.Ext(n.Name()))] {
			files = append(files, n.Path())
		}
	}
	if len(files) == 0 {
		return
	}
	p.mu.Lock()
	now := time.Now()
	if t, ok := p.recent[dirPath]; ok && now.Sub(t) < prefetchRecent {
		p.mu.Unlock()
		return
	}
	for d, t := range p.recent {
		if now.Sub(t) >= prefetchRecent {
			delete(p.recent, d)
		}
	}
	p.recent[dirPath] = now
	p.queue = append(files, p.queue...)
	if len(p.queue) > 4*p.max { // older folders' leftovers go
		p.queue = p.queue[:4*p.max]
	}
	p.mu.Unlock()
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *prefetcher) next() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 {
		return "", false
	}
	f := p.queue[0]
	p.queue = p.queue[1:]
	p.active++
	return f, true
}

func (p *prefetcher) work() {
	for {
		f, ok := p.next()
		if !ok {
			select {
			case <-p.ctx.Done():
				return
			case <-p.wake:
				// Wake the next worker too: one signal may carry many files.
				select {
				case p.wake <- struct{}{}:
				default:
				}
				continue
			}
		}
		if p.ctx.Err() == nil {
			p.fetch(f)
		}
		p.mu.Lock()
		p.active--
		p.mu.Unlock()
	}
}

// fetch reads the start and end of one file through the VFS, which keeps
// what it reads in the cache. Errors only cost the prefetch.
func (p *prefetcher) fetch(name string) {
	if p.hs != nil { // fork P-15: only the start and end, into the header store
		if node, err := p.vfs.Stat(name); err == nil {
			if file, ok := node.(*vfs.File); ok && storable(name, file.Size()) {
				if o, id, ok := pcloudObject(p.ctx, file); ok {
					if err := p.hs.Fill(p.ctx, o, id, o.Size(), o.ModTime(p.ctx)); err != nil {
						fs.Debugf(name, "prefetch: %v", err)
						return
					}
					p.fetched.Add(1)
					return
				}
			}
		}
	}
	h, err := p.vfs.OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		fs.Debugf(name, "prefetch: open: %v", err)
		return
	}
	defer func() { _ = h.Close() }()
	st, err := h.Stat()
	if err != nil {
		return
	}
	size := st.Size()
	buf := make([]byte, prefetchBytes)
	if _, err := h.ReadAt(buf[:min(size, prefetchBytes)], 0); err != nil && err != io.EOF {
		fs.Debugf(name, "prefetch: read start: %v", err)
		return
	}
	if size > prefetchBytes {
		if _, err := h.ReadAt(buf, size-prefetchBytes); err != nil && err != io.EOF {
			fs.Debugf(name, "prefetch: read end: %v", err)
			return
		}
	}
	p.fetched.Add(1)
}

// Flags of the fork's mount (fork P-13).
var (
	prefetchMax     int
	prefetchWorkers int
)

func addPrefetchFlags(cmd *cobra.Command) {
	cmd.Flags().IntVar(&prefetchMax, "prefetch-media", 0,
		"Stratus: when a folder is listed, read the start and end of up to this many photos and videos in it (0 = off)")
	cmd.Flags().IntVar(&prefetchWorkers, "prefetch-workers", 4,
		"Stratus: files prefetched at the same time")
	cmd.Flags().StringVar(&headerDir, "header-cache-dir", "",
		"Stratus: folder of the header store (default: pcsheaders under --cache-dir)")
	cmd.Flags().BoolVar(&fillOn, "header-fill", false,
		"Stratus: with the saved index, store the start and end of every photo and video in the background while the drive is idle")
	cmd.Flags().Float64Var(&fillRate, "header-fill-rate", 2,
		"Stratus: requests per second the background fill makes at most")
	cmd.Flags().Var(&headerMax, "header-cache-max-size",
		"Stratus: keep the start and end of photos and videos (what Explorer reads for details) up to this size (0 = off)")
}

// vfsMetaRoot is the folder of the VFS cache's per-file records ("" without a cache).
func vfsMetaRoot(v *vfs.VFS) string {
	if dc, ok := v.Stats()["diskCache"].(rc.Params); ok {
		if p, ok := dc["pathMeta"].(string); ok {
			return p
		}
	}
	return ""
}

var (
	headerDir string
	headerMax fs.SizeSuffix
)

// newHeaderStore sets up the header store (startFill loads it) when --header-cache-max-size is set; a
// store that cannot open leaves the drive working without it.
func newHeaderStore(v *vfs.VFS) *headerStore {
	if headerMax <= 0 {
		return nil
	}
	dir := headerDir
	if dir == "" {
		dir = filepath.Join(config.GetCacheDir(), "pcsheaders", v.Fs().Name())
	}
	hs, err := newHeaders(dir, int64(headerMax), rangeFetcher(v.Fs()))
	if err != nil {
		fs.Logf(nil, "header store unavailable: %v", err)
		return nil
	}
	hs.metaRoot = vfsMetaRoot(v)
	return hs
}
