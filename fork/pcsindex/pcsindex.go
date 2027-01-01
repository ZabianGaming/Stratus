package pcsindex

import (
	"context"
	"fmt"
	"io"
	"path"
	"sort"
	"sync"
	"time"

	"github.com/rclone/rclone/backend/overview"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/cache"
	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/config/configstruct"
	"github.com/rclone/rclone/fs/fspath"
	"github.com/rclone/rclone/fs/hash"
	bolt "go.etcd.io/bbolt"
)

// dailyRelist is how often the whole remote is listed again (events are hints only).
const dailyRelist = 24 * time.Hour

func init() {
	fs.Register(&fs.RegInfo{
		Name:        "pcsindex",
		Description: "pCloud remote with a saved local index of its folders (Stratus)",
		NewFs:       NewFs,
		// Not one of rclone's documented backends: without this, every start logs
		// "internal error: no overview data found".
		Overview: &overview.BackendConfig{Backend: "pcsindex", Name: "pCloud index (Stratus)"},
		Options: []fs.Option{{
			Name:     "remote",
			Help:     "The pCloud remote to wrap, e.g. \"pcs:\" (a whole remote, no path).",
			Required: true,
		}, {
			Name:     "index_path",
			Help:     "The index file.",
			Required: true,
		}},
	})
}

// Options configure the backend.
type Options struct {
	Remote    string `config:"remote"`
	IndexPath string `config:"index_path"`
}

// Fs serves listings from the index and everything else from the wrapped remote.
type Fs struct {
	fs.Fs    // the wrapped pCloud remote
	name     string
	path     string // index file
	src      Lister
	api      API
	root     string // root folder ID
	st       *Store // nil: no index this run, every call delegates
	features *fs.Features

	once   sync.Once
	cancel context.CancelFunc
	done   chan struct{}

	objMu sync.Mutex
	objs  map[string]*folderObjs // folder → the wrapped remote's objects in it

	dup dupScan // duplicates.go
}

// objTTL is how long a folder's wrapped objects are reused to open its files.
const objTTL = time.Minute

type folderObjs struct {
	mu   sync.Mutex
	at   time.Time
	objs map[string]fs.Object
}

// wrappedObject finds the wrapped remote's object for remote. pcloud's NewObject
// lists the whole parent folder each time, so a folder is listed once and its
// objects reused for a minute: opening 118 photos costs one listing, not 118.
func (f *Fs) wrappedObject(ctx context.Context, remote string) (fs.Object, error) {
	dir := parentOf(remote)
	f.objMu.Lock()
	if f.objs == nil {
		f.objs = map[string]*folderObjs{}
	}
	for d, fo := range f.objs { // drop stale folders
		if d != dir && time.Since(fo.at) > objTTL && fo.mu.TryLock() {
			delete(f.objs, d)
			fo.mu.Unlock()
		}
	}
	fo := f.objs[dir]
	if fo == nil {
		fo = &folderObjs{}
		f.objs[dir] = fo
	}
	f.objMu.Unlock()
	fo.mu.Lock()
	defer fo.mu.Unlock()
	if fo.objs == nil || time.Since(fo.at) > objTTL {
		entries, err := f.Fs.List(ctx, dir)
		if err != nil {
			return f.Fs.NewObject(ctx, remote)
		}
		fo.objs, fo.at = make(map[string]fs.Object, len(entries)), time.Now()
		for _, e := range entries {
			if o, ok := e.(fs.Object); ok {
				fo.objs[o.Remote()] = o
			}
		}
	}
	if o, ok := fo.objs[remote]; ok {
		return o, nil
	}
	return f.Fs.NewObject(ctx, remote)
}

// forgetObjects drops the reused objects of the folder holding remote (after a write).
func (f *Fs) forgetObjects(remote string) {
	f.objMu.Lock()
	delete(f.objs, parentOf(remote))
	f.objMu.Unlock()
}

// forgetFolder drops the reused objects of folder dir ("" = all).
func (f *Fs) forgetFolder(dir string) {
	f.objMu.Lock()
	if dir == "" {
		f.objs = nil
	} else {
		delete(f.objs, dir)
	}
	f.objMu.Unlock()
}

// ReadRanges downloads byte ranges of a file by its pCloud ID (the drive's header
// store, fork P-15). Without the pCloud API it is not available.
func (f *Fs) ReadRanges(ctx context.Context, id string, rs [][2]int64) ([][]byte, error) {
	if rr, ok := f.api.(interface {
		ReadRanges(context.Context, string, [][2]int64) ([][]byte, error)
	}); ok {
		return rr.ReadRanges(ctx, id, rs)
	}
	return nil, fs.ErrorNotImplemented
}

// NewFs wraps opt.Remote. Anything the index cannot serve (a sub-path, a remote
// that is not pCloud) gets the wrapped remote itself.
func NewFs(ctx context.Context, name, root string, m configmap.Mapper) (fs.Fs, error) {
	opt := new(Options)
	if err := configstruct.Set(m, opt); err != nil {
		return nil, err
	}
	info, configName, fsPath, wm, err := fs.ConfigFs(opt.Remote)
	if err != nil {
		return nil, err
	}
	if root != "" || fsPath != "" || info.Name != "pcloud" {
		return cache.Get(ctx, fspath.JoinRootPath(opt.Remote, root))
	}
	wrapped, err := cache.Get(ctx, opt.Remote)
	if err != nil {
		return nil, err
	}
	src, ok := wrapped.(Lister)
	if !ok {
		return wrapped, nil
	}
	api, rootID, err := newAPI(ctx, configName, wm)
	if err != nil {
		return nil, err
	}
	f, err := newIndexFs(ctx, name, wrapped, src, api, rootID, opt.IndexPath)
	if err != nil {
		return nil, err
	}
	cache.PinUntilFinalized(wrapped, f)
	return f, nil
}

// newIndexFs opens the index for the signed-in account. When pCloud cannot be
// reached the index's saved account is used (signing out deletes the index). A
// locked or unusable index leaves the remote working without it.
func newIndexFs(ctx context.Context, name string, wrapped fs.Fs, src Lister, api API, rootID, indexPath string) (*Fs, error) {
	f := &Fs{Fs: wrapped, name: name, path: indexPath, src: src, api: api, root: rootID}
	account, err := api.Account(ctx)
	if err != nil {
		account = storedAccount(indexPath)
		fs.Logf(f, "pCloud unreachable (%v); using the saved index", err)
	}
	if account != "" {
		if st, err := Open(indexPath, account); err != nil {
			fs.Logf(f, "index unavailable (%v); folders list from pCloud", err)
		} else {
			f.st = st
			if a, ok := api.(*restAPI); ok { // listings with content hashes
				f.src = &apiLister{api: a, st: st, root: rootID, flush: wrapped.Features().DirCacheFlush}
			}
		}
	}
	f.features = (&fs.Features{CanHaveEmptyDirectories: true, PartialUploads: true}).Fill(ctx, f).Mask(ctx, wrapped).WrapsFs(f, wrapped)
	f.features.SlowHash = true // pCloud listings carry no MD5 (fork P-13)
	return f, nil
}

// storedAccount reads the account an existing index was built for ("" if none).
func storedAccount(p string) (acc string) {
	db, err := bolt.Open(p, 0o600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
	if err != nil {
		return ""
	}
	defer db.Close()
	_ = db.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(bMeta); b != nil {
			acc = string(b.Get([]byte("account")))
		}
		return nil
	})
	return acc
}

// Name of the remote (as passed into NewFs).
func (f *Fs) Name() string { return f.name }

// Root of the remote: always the wrapped remote's root.
func (f *Fs) Root() string { return "" }

// String describes the remote.
func (f *Fs) String() string { return fmt.Sprintf("pcsindex %s", f.Fs.String()) }

// Features of the remote.
func (f *Fs) Features() *fs.Features { return f.features }

// UnWrap returns the wrapped remote.
func (f *Fs) UnWrap() fs.Fs { return f.Fs }

func (f *Fs) ready() bool { return f.st != nil && f.st.Ready() }

func parentOf(remote string) string {
	if d := path.Dir(remote); d != "." {
		return d
	}
	return ""
}

// List lists a folder from the index (from the wrapped remote until it is built).
func (f *Fs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	if !f.ready() {
		return f.Fs.List(ctx, dir)
	}
	kids, ok := f.st.Children(dir)
	if !ok {
		return nil, fs.ErrorDirNotFound
	}
	entries := make(fs.DirEntries, 0, len(kids))
	for _, it := range kids {
		remote := path.Join(dir, it.Name)
		if it.Folder {
			entries = append(entries, fs.NewDir(remote, it.Modified).SetID(it.ID).SetParentID(it.Parent))
		} else {
			entries = append(entries, &Object{f: f, remote: remote, it: it})
		}
	}
	return entries, nil
}

// NewObject finds a file in the index (in the wrapped remote until it is built).
func (f *Fs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	if !f.ready() {
		return f.Fs.NewObject(ctx, remote)
	}
	it, ok := f.st.Lookup(remote)
	switch {
	case !ok:
		return nil, fs.ErrorObjectNotFound
	case it.Folder:
		return nil, fs.ErrorIsDir
	}
	return &Object{f: f, remote: remote, it: it}, nil
}

// record puts a file the wrapped remote just wrote into the index. A file
// without an ID is left to the feed. Either way its old content hash goes: the
// feed brings the new one.
func (f *Fs) record(ctx context.Context, o fs.Object) {
	if o != nil {
		f.forgetObjects(o.Remote())
	}
	if !f.ready() || o == nil {
		return
	}
	id := idOf(o)
	parent, ok := f.st.Lookup(parentOf(o.Remote()))
	if id == "" || !ok {
		if old, ok := f.st.Lookup(o.Remote()); ok && old.Hash != 0 {
			old.Hash = 0
			if err := f.st.Put(old); err != nil {
				fs.Logf(f, "index: %v", err)
			}
		}
		return
	}
	it := Item{ID: id, Parent: parent.ID, Name: path.Base(o.Remote()), Size: o.Size(), Modified: o.ModTime(ctx)}
	if err := f.st.Put(it); err != nil {
		fs.Logf(f, "index: %v", err)
	}
}

// refresh re-lists the folders holding the given paths (after a folder change).
func (f *Fs) refresh(ctx context.Context, remotes ...string) {
	if !f.ready() {
		return
	}
	var ids []string
	for _, r := range remotes {
		if d, ok := f.st.Lookup(parentOf(r)); ok {
			ids = append(ids, d.ID)
		}
	}
	if _, err := Refresh(ctx, f.src, f.st, ids); err != nil {
		fs.Logf(f, "index: %v (the feed will catch up)", err)
	}
}

// NewestFiles lists every indexed file whose name keep accepts, most recently
// modified first (the drive's background header fill, fork P-16); nil until the
// index is built.
func (f *Fs) NewestFiles(keep func(name string) bool) []fs.Object {
	if !f.ready() {
		return nil
	}
	items := f.st.all()
	byID := make(map[string]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	paths := map[string]string{f.st.Root(): ""}
	var dirPath func(id string, depth int) (string, bool)
	dirPath = func(id string, depth int) (string, bool) {
		if p, ok := paths[id]; ok {
			return p, true
		}
		it, ok := byID[id]
		if !ok || depth > 4096 {
			return "", false
		}
		pp, ok := dirPath(it.Parent, depth+1)
		if !ok {
			return "", false
		}
		p := path.Join(pp, it.Name)
		paths[id] = p
		return p, true
	}
	var out []*Object
	for _, it := range items {
		if it.Folder || !keep(it.Name) {
			continue
		}
		if dir, ok := dirPath(it.Parent, 0); ok {
			out = append(out, &Object{f: f, remote: path.Join(dir, it.Name), it: it})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].it.Modified.After(out[j].it.Modified) })
	objs := make([]fs.Object, len(out))
	for i, o := range out {
		objs[i] = o
	}
	return objs
}

// Put uploads through the wrapped remote and indexes the result.
func (f *Fs) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	o, err := f.Fs.Put(ctx, in, src, options...)
	if err == nil {
		f.record(ctx, o)
	}
	return o, err
}

// Mkdir makes a folder and re-lists its parent to learn its ID.
func (f *Fs) Mkdir(ctx context.Context, dir string) error {
	if err := f.Fs.Mkdir(ctx, dir); err != nil {
		return err
	}
	if _, ok := f.st0().Lookup(dir); !ok {
		f.refresh(ctx, dir)
	}
	return nil
}

// st0 is the store, or an empty one when there is none (lookups miss).
func (f *Fs) st0() interface{ Lookup(string) (Item, bool) } {
	if f.ready() {
		return f.st
	}
	return noStore{}
}

type noStore struct{}

func (noStore) Lookup(string) (Item, bool) { return Item{}, false }

// Rmdir removes an empty folder.
func (f *Fs) Rmdir(ctx context.Context, dir string) error {
	if err := f.Fs.Rmdir(ctx, dir); err != nil {
		return err
	}
	if it, ok := f.st0().Lookup(dir); ok && dir != "" {
		if err := f.st.Remove(it.ID); err != nil {
			fs.Logf(f, "index: %v", err)
		}
	}
	return nil
}

func unwrapObject(ctx context.Context, o fs.Object) (fs.Object, error) {
	if io, ok := o.(*Object); ok {
		return io.resolve(ctx)
	}
	return o, nil
}

// Move moves a file on the server and in the index.
func (f *Fs) Move(ctx context.Context, src fs.Object, remote string) (fs.Object, error) {
	do := f.Fs.Features().Move
	if do == nil {
		return nil, fs.ErrorCantMove
	}
	w, err := unwrapObject(ctx, src)
	if err != nil {
		return nil, err
	}
	o, err := do(ctx, w, remote)
	if err != nil {
		return nil, err
	}
	if old, nu := idOf(src), idOf(o); f.ready() && old != "" && old != nu {
		_ = f.st.Remove(old)
	}
	f.record(ctx, o)
	return o, nil
}

// DirMove moves a folder on the server, then re-lists both parents.
func (f *Fs) DirMove(ctx context.Context, src fs.Fs, srcRemote, dstRemote string) error {
	do := f.Fs.Features().DirMove
	if do == nil {
		return fs.ErrorCantDirMove
	}
	if s, ok := src.(*Fs); ok {
		src = s.Fs
	}
	if err := do(ctx, src, srcRemote, dstRemote); err != nil {
		return err
	}
	f.refresh(ctx, srcRemote, dstRemote)
	return nil
}

// About reports the wrapped remote's space.
func (f *Fs) About(ctx context.Context) (*fs.Usage, error) {
	if do := f.Fs.Features().About; do != nil {
		return do(ctx)
	}
	return nil, fs.ErrorNotImplemented
}

// DirCacheFlush flushes the wrapped remote's folder ID cache.
func (f *Fs) DirCacheFlush() {
	if do := f.Fs.Features().DirCacheFlush; do != nil {
		do()
	}
}

// ChangeNotify follows pCloud's feed into the index and reports the folders that
// changed (path "" = everything). Without an index the wrapped remote's own
// notifications are used.
func (f *Fs) ChangeNotify(ctx context.Context, notify func(string, fs.EntryType), ch <-chan time.Duration) {
	if f.st == nil {
		if do := f.Fs.Features().ChangeNotify; do != nil {
			do(ctx, notify, ch)
		}
		return
	}
	f.once.Do(func() {
		fctx, cancel := context.WithCancel(ctx)
		f.cancel, f.done = cancel, make(chan struct{})
		go func() {
			for range ch { // the interval does not matter: the feed long-polls
			}
			cancel()
		}()
		go func() {
			defer close(f.done)
			Follow(fctx, f.api, f.src, f.root, f.st, func(p string) {
				f.forgetFolder(p) // its files' wrapped objects are stale (review I1)
				notify(p, fs.EntryDirectory)
			}, dailyRelist)
		}()
	})
}

// Shutdown stops the feed and closes the index.
func (f *Fs) Shutdown(ctx context.Context) error {
	f.stopScan()
	if f.cancel != nil {
		f.cancel()
		<-f.done
	}
	if f.st != nil {
		f.st.Close()
	}
	if do := f.Fs.Features().Shutdown; do != nil {
		return do(ctx)
	}
	return nil
}

// Object is a file listed from the index; it finds the wrapped remote's object
// only when its content or server state is needed.
type Object struct {
	f      *Fs
	remote string
	it     Item
	mu     sync.Mutex
	o      fs.Object
}

func (o *Object) resolve(ctx context.Context) (fs.Object, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.o == nil {
		w, err := o.f.wrappedObject(ctx, o.remote)
		if err != nil {
			return nil, err
		}
		o.o = w
	}
	return o.o, nil
}

// Fs is the remote this object is part of.
func (o *Object) Fs() fs.Info { return o.f }

// String is the object's path.
func (o *Object) String() string { return o.remote }

// Remote is the object's path.
func (o *Object) Remote() string { return o.remote }

// ModTime from the index.
func (o *Object) ModTime(context.Context) time.Time { return o.it.Modified }

// Size from the index.
func (o *Object) Size() int64 { return o.it.Size }

// Storable: always.
func (o *Object) Storable() bool { return true }

// ID is the pCloud file ID.
func (o *Object) ID() string { return o.it.ID }

// Hash asks the wrapped object.
func (o *Object) Hash(ctx context.Context, ty hash.Type) (string, error) {
	w, err := o.resolve(ctx)
	if err != nil {
		return "", err
	}
	return w.Hash(ctx, ty)
}

// SetModTime sets the time on the server and in the index.
func (o *Object) SetModTime(ctx context.Context, t time.Time) error {
	w, err := o.resolve(ctx)
	if err != nil {
		return err
	}
	if err := w.SetModTime(ctx, t); err != nil {
		return err
	}
	o.it.Modified = t
	o.f.record(ctx, w)
	return nil
}

// Open reads through the wrapped object.
func (o *Object) Open(ctx context.Context, options ...fs.OpenOption) (io.ReadCloser, error) {
	w, err := o.resolve(ctx)
	if err != nil {
		return nil, err
	}
	return w.Open(ctx, options...)
}

// Update uploads new content through the wrapped object and indexes it.
func (o *Object) Update(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) error {
	w, err := o.resolve(ctx)
	if err != nil {
		return err
	}
	if err := w.Update(ctx, in, src, options...); err != nil {
		return err
	}
	o.it.Size, o.it.Modified = w.Size(), w.ModTime(ctx)
	o.f.record(ctx, w)
	return nil
}

// Remove deletes the file on the server and from the index.
func (o *Object) Remove(ctx context.Context) error {
	w, err := o.resolve(ctx)
	if err != nil {
		return err
	}
	if err := w.Remove(ctx); err != nil {
		return err
	}
	o.f.forgetObjects(o.remote)
	if o.f.ready() {
		_ = o.f.st.Remove(o.it.ID)
	}
	return nil
}

// UnWrap returns the wrapped object (nil if it cannot be found).
func (o *Object) UnWrap() fs.Object {
	w, _ := o.resolve(context.Background())
	return w
}

var (
	_ fs.Fs              = (*Fs)(nil)
	_ fs.Mover           = (*Fs)(nil)
	_ fs.DirMover        = (*Fs)(nil)
	_ fs.Abouter         = (*Fs)(nil)
	_ fs.ChangeNotifier  = (*Fs)(nil)
	_ fs.Shutdowner      = (*Fs)(nil)
	_ fs.UnWrapper       = (*Fs)(nil)
	_ fs.Object          = (*Object)(nil)
	_ fs.IDer            = (*Object)(nil)
	_ fs.ObjectUnWrapper = (*Object)(nil)
)
