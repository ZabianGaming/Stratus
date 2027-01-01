package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"time"

	"github.com/rclone/rclone/backend/pcloud/api"
	"github.com/rclone/rclone/fs"
)

// Fork P-22 (ADR-0027): the index lists folders through pCloud's own listfolder,
// because rclone's pcloud objects drop the content hash that every listing carries.
// Names, sizes, times and IDs are read the way rclone's pcloud backend reads them.

const listTries = 3

// listRetryWait is the pause before a failed listing is asked for again.
var listRetryWait = time.Second

// codeNoFolder is pCloud's "directory does not exist".
const codeNoFolder = 2005

// contentHasher is a listed file that knows pCloud's content hash (0: unknown).
type contentHasher interface{ ContentHash() uint64 }

// listedFile is one file of a listing.
type listedFile struct {
	remote, id string
	size       int64
	modified   time.Time
	hash       uint64
}

func (l listedFile) Fs() fs.Info                       { return nil }
func (l listedFile) String() string                    { return l.remote }
func (l listedFile) Remote() string                    { return l.remote }
func (l listedFile) ModTime(context.Context) time.Time { return l.modified }
func (l listedFile) Size() int64                       { return l.size }
func (l listedFile) ID() string                        { return l.id }
func (l listedFile) ContentHash() uint64               { return l.hash }

// listFolder asks pCloud for a folder's contents. A server fault or a broken
// connection is tried again; a refused log-in or a rate limit never is. An answer
// that is not the folder asked for is an error, never an empty folder.
func (a *restAPI) listFolder(ctx context.Context, id string, recursive bool) ([]api.Item, error) {
	if len(id) < 2 || id[0] != 'd' {
		return nil, fmt.Errorf("pcsindex: %q is not a folder ID", id)
	}
	q := url.Values{"folderid": {id[1:]}}
	if recursive {
		q.Set("recursive", "1")
	}
	var err error
	for try := 0; try < listTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(listRetryWait):
			}
		}
		var r api.ItemResult
		if err = a.call(ctx, "/listfolder", q, &r); err == nil {
			err = apiResult{r.Result, r.ErrorString}.err()
		}
		if err == nil {
			if !r.Metadata.IsFolder || fmt.Sprint("d", r.Metadata.FolderID) != id {
				return nil, errors.New("pcsindex: pCloud's answer is not the folder asked for")
			}
			return r.Metadata.Contents, nil
		}
		var refused *refusedError
		if errors.As(err, &refused) {
			if refused.code == codeNoFolder {
				return nil, fs.ErrorDirNotFound
			}
			return nil, err
		}
		if errors.Is(err, ErrAuth) || errors.Is(err, ErrRateLimited) || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, err
}

// entries turns listed items under dir into entries, folders before what is in them.
func (a *restAPI) entries(dir string, items []api.Item, out fs.DirEntries) fs.DirEntries {
	for i := range items {
		it := &items[i]
		remote := path.Join(dir, a.enc.ToStandardName(it.Name))
		if it.IsFolder {
			out = append(out, fs.NewDir(remote, it.ModTime()).SetID(it.ID))
			out = a.entries(remote, it.Contents, out)
		} else {
			out = append(out, listedFile{remote: remote, id: it.ID, size: it.Size, modified: it.ModTime(), hash: it.Hash})
		}
	}
	return out
}

// apiLister lists by path like the wrapped remote, finding folder IDs in the index.
type apiLister struct {
	api   *restAPI
	st    *Store
	root  string
	flush func() // the wrapped remote's folder-ID cache
}

// DirCacheFlush flushes the wrapped remote's folder-ID cache.
func (l *apiLister) DirCacheFlush() {
	if l.flush != nil {
		l.flush()
	}
}

func (l *apiLister) folderID(dir string) (string, error) {
	if dir == "" {
		return l.root, nil
	}
	if it, ok := l.st.Lookup(dir); ok && it.Folder {
		return it.ID, nil
	}
	return "", fs.ErrorDirNotFound
}

// List lists one folder.
func (l *apiLister) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	id, err := l.folderID(dir)
	if err != nil {
		return nil, err
	}
	items, err := l.api.listFolder(ctx, id, false)
	if err != nil {
		return nil, err
	}
	return l.api.entries(dir, items, nil), nil
}

// ListR lists a folder with everything in it. pCloud refuses that for the account's
// top folder (rclone issue 9315), so each folder in it is listed in turn. Nothing
// is delivered unless every listing succeeded.
func (l *apiLister) ListR(ctx context.Context, dir string, cb fs.ListRCallback) error {
	id, err := l.folderID(dir)
	if err != nil {
		return err
	}
	items, err := l.api.listFolder(ctx, id, id != "d0")
	if err != nil {
		return err
	}
	if id == "d0" {
		for i := range items {
			if items[i].IsFolder {
				if items[i].Contents, err = l.api.listFolder(ctx, items[i].ID, true); err != nil {
					return err
				}
			}
		}
	}
	return cb(l.api.entries(dir, items, nil))
}
