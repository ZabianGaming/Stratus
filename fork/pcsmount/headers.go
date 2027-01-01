//go:build windows

package pcsmount

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/lib/encoder"
	"github.com/rclone/rclone/vfs"
)

// Fork P-15 (ADR-0023): the header store keeps the parts of photos and videos
// Explorer reads for details and small thumbnails, apart from the file cache.
// Measured (docs/test-results/2026-12-18-explorer-reads.md): 64 KB at the start
// and 64 KB at the end; Windows asks in 64 KB blocks even with direct I/O.
const (
	hdrHead  = 64 << 10
	hdrTail  = 64 << 10
	hdrMagic = "PCSHDR02"
	// hdrMagicV1 entries were written before P-19: one kept whole over
	// hdrWhole is a photo from when the limit was 1 MB (trimWhole cuts it);
	// since P-19 such an entry is a whole-read type (PNG) and stays.
	hdrMagicV1 = "PCSHDR01"
	// hdrWholeMax: PNG, GIF and BMP are kept whole up to this size (P-19).
	hdrWholeMax = 16 << 20
	// hdrWhole: files up to this size are kept whole. One request for the
	// whole file costs less than two for its ends (pCloud answers about 2 a
	// second per connection), and Explorer's thumbnails can use it all. Kept
	// at 256 KB (at most twice the ends): at 1 MB, whole small photos took
	// 7.7 GB of a 10 GB store on a real library (fork P-18, 2026-12-21).
	hdrWhole = 256 << 10
	hdrMeta  = 8 + 4*8 // magic, size, modified (unix s), head length, tail length
)

// wholeFile types are read whole by Explorer (PNG even for details): kept
// whole up to hdrWholeMax (fork P-19; before, not stored).
var wholeFile = map[string]bool{".png": true, ".gif": true, ".bmp": true}

func extOf(name string) string { return strings.ToLower(path.Ext(name)) }

// headerType reports whether a file of this type is stored (its start and
// end, or all of it).
func headerType(name string) bool { return mediaExt[extOf(name)] }

// storable reports whether this file is stored: a whole-read type only up to
// hdrWholeMax.
func storable(name string, size int64) bool {
	if wholeFile[extOf(name)] {
		return size <= hdrWholeMax
	}
	return headerType(name)
}

// keepWhole reports whether the whole file is stored rather than its ends.
func keepWhole(name string, size int64) bool {
	return size <= hdrWhole || wholeFile[extOf(name)]
}

// fetchFunc downloads ranges ([start, length]) of object o (pCloud ID id).
type fetchFunc func(ctx context.Context, o fs.Object, id string, rs [][2]int64) ([][]byte, error)

// rangeFetcher uses the saved index's direct ranged reads (one download link per
// file, fork P-14) when the remote has them, else ranged opens of the object.
func rangeFetcher(f fs.Fs) fetchFunc {
	type ranger interface {
		ReadRanges(ctx context.Context, id string, rs [][2]int64) ([][]byte, error)
	}
	rr, _ := f.(ranger)
	return func(ctx context.Context, o fs.Object, id string, rs [][2]int64) ([][]byte, error) {
		if rr != nil {
			out, err := rr.ReadRanges(ctx, id, rs)
			if !errors.Is(err, fs.ErrorNotImplemented) {
				return out, err
			}
		}
		out := make([][]byte, len(rs))
		for i, r := range rs {
			rc, err := o.Open(ctx, &fs.RangeOption{Start: r[0], End: r[0] + r[1] - 1})
			if err != nil {
				return nil, err
			}
			out[i], err = io.ReadAll(io.LimitReader(rc, r[1]))
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
		}
		return out, nil // (fallback, not the pCloud path: one range after the other)
	}
}

type hdrEntry struct {
	size, mod  int64
	head, tail int64
	used       time.Time
	touched    time.Time // last time the file's own time was updated (LRU over restarts)
	v1         bool      // written before P-19 (see hdrMagicV1)
}

func (e *hdrEntry) disk() int64 { return hdrMeta + e.head + e.tail }

// headerStore is one file per item (<pCloud ID>.hdr) in dir, at most budget bytes,
// least recently used entries removed first. Entries are written whole (temporary
// file, then rename), so a stop or crash loses none and leaves no torn entry.
type headerStore struct {
	dir      string
	budget   int64
	fetch    fetchFunc
	metaRoot string // the VFS cache's record folder (vfsMeta): dirty flag and ranges held

	mu       sync.Mutex
	ents     map[string]*hdrEntry
	used     int64
	inflight map[string]chan struct{}
	looked   map[string]bool // while loading: entries already read or known missing; nil after
	broken   bool            // the folder could not be read: nothing is added
	loaded   chan struct{}   // closed when every entry is read

	afterLookup func() // test hook: between Get's lookup and its read
}

// newHeaders is a store over dir whose entries are not read yet: load reads them.
// Until then an entry is looked up on disk when it is asked for, so the drive
// does not wait for thousands of files (fork P-23).
func newHeaders(dir string, budget int64, fetch fetchFunc) (*headerStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &headerStore{dir: dir, budget: budget, fetch: fetch, ents: map[string]*hdrEntry{}, inflight: map[string]chan struct{}{},
		looked: map[string]bool{}, loaded: make(chan struct{})}, nil
}

// openHeaders is newHeaders with every entry read.
func openHeaders(dir string, budget int64, fetch fetchFunc) (*headerStore, error) {
	h, err := newHeaders(dir, budget, fetch)
	if err != nil {
		return nil, err
	}
	return h, h.load(context.Background())
}

var beforeLoadHook func() // test hook: before the loader reads an entry

// load reads every entry, drops torn ones and the temporary files of interrupted
// writes, then applies the budget. Entries found, written or removed meanwhile are
// left as they are. Called once.
func (h *headerStore) load(ctx context.Context) error {
	start := time.Now()
	des, err := os.ReadDir(h.dir)
	if err != nil { // what it holds is unknown, so nothing may be added
		h.mu.Lock()
		h.broken = true
		h.mu.Unlock()
		return err
	}
	for _, de := range des {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if beforeLoadHook != nil {
			beforeLoadHook()
		}
		name := de.Name()
		id, ok := strings.CutSuffix(name, ".hdr")
		if !ok {
			h.mu.Lock()
			if h.inflight[strings.TrimSuffix(name, ".hdr.tmp")] == nil { // not being written now
				_ = os.Remove(filepath.Join(h.dir, name))
			}
			h.mu.Unlock()
			continue
		}
		h.mu.Lock()
		looked := h.looked[id]
		h.mu.Unlock()
		if looked {
			continue
		}
		e, err := readMeta(h.file(id)) // without the lock: a first read can be slow
		h.mu.Lock()
		if !h.looked[id] {
			h.add(id, e, err)
		}
		h.mu.Unlock()
	}
	h.mu.Lock()
	h.looked = nil
	h.evict()
	n := len(h.ents)
	close(h.loaded)
	h.mu.Unlock()
	fs.Infof(nil, "headers: %d entries read in %v", n, time.Since(start).Round(time.Millisecond))
	return nil
}

// waitLoaded waits until every entry is read; false when ctx ended first.
func (h *headerStore) waitLoaded(ctx context.Context) bool {
	select {
	case <-h.loaded:
		return true
	case <-ctx.Done():
		return false
	}
}

// add records what reading id's file gave. Called with mu held, while loading.
func (h *headerStore) add(id string, e *hdrEntry, err error) {
	h.looked[id] = true
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			fs.Debugf(nil, "headers: dropping %s: %v", id, err)
			_ = os.Remove(h.file(id))
		}
		return
	}
	h.ents[id] = e
	h.used += e.disk()
}

// find is id's entry, read from disk if the loader has not come to it yet. Every
// use of an entry goes through it, so the loader never undoes a later change.
// Called with mu held.
func (h *headerStore) find(id string) *hdrEntry {
	if h.looked != nil && !h.looked[id] {
		e, err := readMeta(h.file(id))
		h.add(id, e, err)
	}
	return h.ents[id]
}

func readMeta(p string) (*hdrEntry, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, hdrMeta)
	if _, err := io.ReadFull(f, b); err != nil || (string(b[:8]) != hdrMagic && string(b[:8]) != hdrMagicV1) {
		return nil, errors.New("not a header entry")
	}
	le := binary.LittleEndian
	e := &hdrEntry{size: int64(le.Uint64(b[8:])), mod: int64(le.Uint64(b[16:])),
		head: int64(le.Uint64(b[24:])), tail: int64(le.Uint64(b[32:])), v1: string(b[:8]) == hdrMagicV1}
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if e.head < 0 || e.tail < 0 || st.Size() != e.disk() {
		return nil, errors.New("torn entry")
	}
	e.used, e.touched = st.ModTime(), st.ModTime()
	return e, nil
}

func (h *headerStore) file(id string) string { return filepath.Join(h.dir, id+".hdr") }

// Used is the bytes the store holds.
func (h *headerStore) Used() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.used
}

// entry returns id's entry if it matches size and modified time; a stale entry
// is removed. Called with mu held.
func (h *headerStore) entry(id string, size int64, mod time.Time) *hdrEntry {
	e := h.find(id)
	if e == nil {
		return nil
	}
	if e.size != size || e.mod != mod.Unix() {
		h.remove(id)
		return nil
	}
	return e
}

func (h *headerStore) remove(id string) {
	if e := h.find(id); e != nil {
		h.used -= e.disk()
		delete(h.ents, id)
		_ = os.Remove(h.file(id))
	}
}

// Has reports whether id's start and end are stored for this size and time.
func (h *headerStore) Has(id string, size int64, mod time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entry(id, size, mod) != nil
}

// Forget drops id's entry.
func (h *headerStore) Forget(id string) {
	h.mu.Lock()
	h.remove(id)
	h.mu.Unlock()
}

// Get copies [off, off+len(p)) of the file into p if the store holds all of it
// (a read reaching the end of the file comes back short).
func (h *headerStore) Get(id string, size int64, mod time.Time, off int64, p []byte) (int, bool) {
	h.mu.Lock()
	e := h.entry(id, size, mod)
	if e == nil {
		h.mu.Unlock()
		return 0, false
	}
	end := min(off+int64(len(p)), size)
	var at int64
	switch {
	case off >= size:
		h.mu.Unlock()
		return 0, true
	case end <= e.head:
		at = hdrMeta + off
	case off >= size-e.tail:
		at = hdrMeta + e.head + off - (size - e.tail)
	default:
		h.mu.Unlock()
		return 0, false
	}
	now := time.Now()
	e.used = now
	touch := now.Sub(e.touched) > time.Hour
	if touch {
		e.touched = now
	}
	h.mu.Unlock()
	if h.afterLookup != nil {
		h.afterLookup()
	}
	f, err := os.Open(h.file(id))
	if err != nil {
		return 0, false
	}
	defer f.Close()
	n, err := f.ReadAt(p[:end-off], at)
	if err != nil && n != int(end-off) {
		return 0, false
	}
	h.mu.Lock()
	same := h.ents[id] == e // not replaced (trimmed) while read: the offsets held
	h.mu.Unlock()
	if !same {
		return 0, false
	}
	if touch {
		_ = os.Chtimes(h.file(id), now, now)
	}
	return n, true
}

// Fill fetches and stores the start and end of o (pCloud ID id). Concurrent
// fills of one file share the first's result.
func (h *headerStore) Fill(ctx context.Context, o fs.Object, id string, size int64, mod time.Time) error {
	for {
		h.mu.Lock()
		if h.entry(id, size, mod) != nil {
			h.mu.Unlock()
			return nil
		}
		if h.broken {
			h.mu.Unlock()
			return errors.New("headers: the store could not be read")
		}
		ch, busy := h.inflight[id]
		if !busy {
			ch = make(chan struct{})
			h.inflight[id] = ch
			h.mu.Unlock()
			break
		}
		h.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() {
		h.mu.Lock()
		close(h.inflight[id])
		delete(h.inflight, id)
		h.mu.Unlock()
	}()
	head, tail := int64(hdrHead), int64(hdrTail)
	rs := [][2]int64{{0, head}, {size - tail, tail}}
	if keepWhole(o.Remote(), size) { // all of it in one request, as the start
		head, tail, rs = size, 0, [][2]int64{{0, size}}
	}
	got, err := h.fetch(ctx, o, id, rs)
	if err != nil {
		return err
	}
	for i, r := range rs {
		if int64(len(got[i])) != r[1] {
			return fmt.Errorf("headers: %s: got %d bytes of range %d, want %d", id, len(got[i]), i, r[1])
		}
	}
	b := make([]byte, hdrMeta, hdrMeta+head+tail)
	copy(b, hdrMagic)
	le := binary.LittleEndian
	le.PutUint64(b[8:], uint64(size))
	le.PutUint64(b[16:], uint64(mod.Unix()))
	le.PutUint64(b[24:], uint64(head))
	le.PutUint64(b[32:], uint64(tail))
	for _, g := range got {
		b = append(b, g...)
	}
	tmp := h.file(id) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, h.file(id)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	now := time.Now()
	h.mu.Lock()
	h.remove(id)
	e := &hdrEntry{size: size, mod: mod.Unix(), head: head, tail: tail, used: now, touched: now}
	h.ents[id] = e
	h.used += e.disk()
	h.evict()
	h.mu.Unlock()
	return nil
}

// trimWhole cuts entries an older store kept whole, for files now over
// hdrWhole, to their start and end, from the bytes on disk (fork P-18). It
// keeps each entry's last use and returns how many it cut.
func (h *headerStore) trimWhole(ctx context.Context) int {
	if !h.waitLoaded(ctx) {
		return 0
	}
	h.mu.Lock()
	var ids []string
	for id, e := range h.ents {
		if e.v1 && e.size > hdrWhole && e.head == e.size && e.tail == 0 {
			ids = append(ids, id)
		}
	}
	h.mu.Unlock()
	n := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		h.mu.Lock()
		e := h.ents[id]
		h.mu.Unlock()
		if e == nil || e.head != e.size || e.tail != 0 {
			continue
		}
		b := make([]byte, hdrMeta+hdrHead+hdrTail)
		f, err := os.Open(h.file(id))
		if err != nil {
			continue
		}
		_, err1 := f.ReadAt(b[hdrMeta:hdrMeta+hdrHead], hdrMeta)
		_, err2 := f.ReadAt(b[hdrMeta+hdrHead:], hdrMeta+e.size-hdrTail)
		_ = f.Close()
		if err1 != nil || err2 != nil {
			continue
		}
		copy(b, hdrMagic)
		le := binary.LittleEndian
		le.PutUint64(b[8:], uint64(e.size))
		le.PutUint64(b[16:], uint64(e.mod))
		le.PutUint64(b[24:], hdrHead)
		le.PutUint64(b[32:], hdrTail)
		h.mu.Lock()
		if h.ents[id] != e { // changed meanwhile
			h.mu.Unlock()
			continue
		}
		tmp := h.file(id) + ".tmp"
		if err := os.WriteFile(tmp, b, 0o600); err != nil {
			h.mu.Unlock()
			continue
		}
		_ = os.Chtimes(tmp, e.touched, e.touched)
		if err := os.Rename(tmp, h.file(id)); err != nil { // held open: next start
			_ = os.Remove(tmp)
			h.mu.Unlock()
			continue
		}
		ne := &hdrEntry{size: e.size, mod: e.mod, head: hdrHead, tail: hdrTail, used: e.used, touched: e.touched}
		h.used += ne.disk() - e.disk()
		h.ents[id] = ne
		h.mu.Unlock()
		n++
	}
	if n > 0 {
		fs.Infof(nil, "headers: kept only the start and end of %d photos stored whole before", n)
	}
	return n
}

// evict removes least recently used entries until the store fits its budget,
// a twentieth of it at a time. While loading it waits: the oldest is not known
// yet. Called with mu held.
func (h *headerStore) evict() {
	if h.looked != nil || h.used <= h.budget {
		return
	}
	ids := make([]string, 0, len(h.ents))
	for id := range h.ents {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return h.ents[ids[i]].used.Before(h.ents[ids[j]].used) })
	target := h.budget - h.budget/20
	for _, id := range ids {
		if h.used <= target {
			break
		}
		h.remove(id)
	}
}

// pcloudObject is the file's listed object and pCloud ID, if its listing still
// describes what the drive has (not changed through the drive since).
func pcloudObject(ctx context.Context, file *vfs.File) (fs.Object, string, bool) {
	o, ok := file.DirEntry().(fs.Object)
	if !ok {
		return nil, "", false
	}
	ider, ok := o.(fs.IDer)
	if !ok || ider.ID() == "" {
		return nil, "", false
	}
	if o.Size() != file.Size() || o.ModTime(ctx).Unix() != file.ModTime().Unix() {
		return o, ider.ID(), false
	}
	return o, ider.ID(), true
}

// cacheState reads the VFS cache's record of a file: whether it holds changes
// not uploaded yet (saved at the first write) and which ranges it holds.
func (h *headerStore) cacheState(remote string) (dirty bool, rs [][2]int64) {
	if h.metaRoot == "" {
		return false, nil
	}
	b, err := os.ReadFile(filepath.Join(h.metaRoot, filepath.FromSlash(encoder.OS.FromStandardPath(remote))))
	if err != nil {
		return false, nil
	}
	var info struct {
		Dirty bool
		Rs    []struct{ Pos, Size int64 }
	}
	if json.Unmarshal(b, &info) != nil {
		return true, nil // unreadable: assume changed, let the VFS answer
	}
	for _, r := range info.Rs {
		rs = append(rs, [2]int64{r.Pos, r.Size})
	}
	return info.Dirty, rs
}

func holds(rs [][2]int64, off, end int64) bool {
	for _, r := range rs {
		if r[0] <= off && end <= r[0]+r[1] {
			return true
		}
	}
	return false
}

// serve answers a read of file from the store, fetching the file's start and end
// first if the read lies in them. false: the VFS answers it.
func (h *headerStore) serve(ctx context.Context, file *vfs.File, p []byte, off int64) (int, bool) {
	if h == nil || !storable(file.Name(), file.Size()) {
		return 0, false
	}
	o, id, ok := pcloudObject(ctx, file)
	if !ok {
		if id != "" {
			h.Forget(id) // changed through the drive: the stored start may be old
		}
		return 0, false
	}
	dirty, cached := h.cacheState(file.Path())
	if dirty { // changed through the drive, maybe keeping size and time (review I2)
		h.Forget(id)
		return 0, false
	}
	size, mod := o.Size(), o.ModTime(ctx)
	if n, ok := h.Get(id, size, mod, off, p); ok {
		return n, true
	}
	end := min(off+int64(len(p)), size)
	header := end <= min(int64(hdrHead), size) || off >= size-hdrTail || keepWhole(file.Name(), size)
	if !header || holds(cached, off, end) {
		return 0, false // not a header read, or the cache already holds it (review I4)
	}
	// A program waits on this read: give up soon and let the VFS try.
	fctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := h.Fill(fctx, o, id, size, mod); err != nil {
		fs.Debugf(file.Path(), "headers: %v", err)
		return 0, false
	}
	return h.Get(id, size, mod, off, p)
}
