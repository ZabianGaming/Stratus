package pcsindex

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/text/unicode/norm"
)

// Fork P-20 (ADR-0025): search the saved index. It reads only the local file and
// never asks pCloud.

// maxHits caps one search's results.
const maxHits = 200

// Query is one search. Zero fields do not filter.
type Query struct {
	Text    string    `json:"text"`     // every word must be in the name
	Kind    string    `json:"kind"`     // a fileKinds key, "folder" or "other"
	MinSize int64     `json:"min_size"` // files of at least this many bytes
	MaxSize int64     `json:"max_size"` // files smaller than this
	After   time.Time `json:"after"`    // modified at or after
	Before  time.Time `json:"before"`   // modified before
	Limit   int       `json:"limit"`    // at most maxHits
}

// Hit is one file or folder found.
type Hit struct {
	Remote   string    `json:"remote"`
	Folder   bool      `json:"folder,omitempty"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Index states of a Result.
const (
	SearchReady    = "ready"
	SearchBuilding = "building" // the first listing has not finished
	SearchNone     = "none"     // no index this run
)

// Result is a search's answer. Items is only meaningful when State is SearchReady.
type Result struct {
	State  string    `json:"state"`
	Items  []Hit     `json:"items"`
	Total  int       `json:"total"`
	More   bool      `json:"more"`
	Listed time.Time `json:"listed"` // last full listing
}

var fileKinds = map[string]string{
	"photo":    " jpg jpeg jpe jfif heic heif png gif bmp webp avif tif tiff dng raw cr2 cr3 nef arw orf rw2 raf srw pef svg psd ",
	"video":    " mp4 mov m4v avi mkv wmv webm mpg mpeg 3gp 3g2 mts m2ts flv vob ogv ",
	"audio":    " mp3 m4a aac wav flac ogg oga opus wma aif aiff mid midi ",
	"document": " pdf doc docx docm dot dotx odt rtf txt md xls xlsx xlsm xlsb csv ods ppt pptx pptm pps ppsx odp pages numbers key epub mobi htm html xml json one ",
	"archive":  " zip rar 7z tar gz tgz bz2 xz zst iso cab ",
}

func kindOf(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if ext != "" {
		for k, exts := range fileKinds {
			if strings.Contains(exts, " "+ext+" ") {
				return k
			}
		}
	}
	return "other"
}

// foldName makes names comparable: case, and accents stored as one or two characters.
func foldName(s string) string { return strings.ToLower(norm.NFC.String(s)) }

func (q Query) matches(it Item, words []string) bool {
	if it.Folder && (q.MinSize > 0 || q.MaxSize > 0) ||
		q.MinSize > 0 && it.Size < q.MinSize || q.MaxSize > 0 && it.Size >= q.MaxSize ||
		!q.After.IsZero() && it.Modified.Before(q.After) || !q.Before.IsZero() && !it.Modified.Before(q.Before) {
		return false
	}
	if q.Kind != "" && (it.Folder != (q.Kind == "folder") || !it.Folder && kindOf(it.Name) != q.Kind) {
		return false
	}
	name := foldName(it.Name)
	for _, w := range words {
		if !strings.Contains(name, w) {
			return false
		}
	}
	return true
}

// Search finds items by name and filters, most recently modified first.
func (st *Store) Search(ctx context.Context, q Query) (Result, error) {
	res := Result{State: SearchReady, Items: []Hit{}}
	if _, ok := fileKinds[q.Kind]; !ok && q.Kind != "" && q.Kind != "folder" && q.Kind != "other" {
		return res, fmt.Errorf("search: unknown kind %q", q.Kind)
	}
	if q.Limit <= 0 || q.Limit > maxHits {
		q.Limit = maxHits
	}
	words := strings.Fields(foldName(q.Text))
	root := st.Root()
	res.Listed = st.ListedAt()
	err := st.db.View(func(tx *bolt.Tx) error {
		var found []Item
		n := 0
		c := tx.Bucket(bItems).Cursor()
		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			if n++; n%1024 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			if it, ok := get(tx, string(k)); ok && q.matches(it, words) {
				found = append(found, it)
			}
		}
		sort.Slice(found, func(i, j int) bool {
			a, b := found[i], found[j]
			if !a.Modified.Equal(b.Modified) {
				return a.Modified.After(b.Modified)
			}
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.ID < b.ID
		})
		res.Total = len(found)
		for _, it := range found {
			if len(res.Items) == q.Limit {
				break
			}
			if p, ok := pathOf(tx, root, it.ID); ok {
				res.Items = append(res.Items, Hit{Remote: p, Folder: it.Folder, Size: it.Size, Modified: it.Modified})
			} else {
				res.Total-- // not under the drive's root
			}
		}
		res.More = res.Total > len(res.Items)
		return nil
	})
	return res, err
}

// Search answers from the index, or says why there is none. It never lists pCloud.
func (f *Fs) Search(ctx context.Context, q Query) (Result, error) {
	switch {
	case f.st == nil:
		return Result{State: SearchNone, Items: []Hit{}}, nil
	case !f.st.Ready():
		return Result{State: SearchBuilding, Items: []Hit{}}, nil
	}
	return f.st.Search(ctx, q)
}
