package pcsindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/rclone/rclone/backend/pcloud/api"
	"github.com/rclone/rclone/fs"
	bolt "go.etcd.io/bbolt"
)

// Fork P-22 (ADR-0027): files with identical content. The index's hash and size
// pick the candidates; only files whose pCloud checksums are equal are reported.
// Checksums are saved in the index file, so results come from this PC and a scan
// that stopped continues where it was. Nothing here changes a file.

const (
	dupGroupsPage = 50  // groups in one answer
	dupFilesMax   = 100 // files listed per group
	scanMaxFails  = 3   // requests failing in a row before a scan gives up
)

// checksumPause is the pause between two checksum requests: bursts make pCloud
// block an address.
var checksumPause = 250 * time.Millisecond

// Checksum is pCloud's checksum of a file, with the hash and size it was made for.
type Checksum struct {
	Sum  string // "sha256:…" or "sha1:…"
	Hash uint64
	Size int64
}

// Checksum asks pCloud for a file's checksum. pCloud computes it; nothing downloads.
func (a *restAPI) Checksum(ctx context.Context, id string) (Checksum, error) {
	if len(id) < 2 || id[0] != 'f' {
		return Checksum{}, fmt.Errorf("pcsindex: %q is not a file ID", id)
	}
	var r api.ChecksumFileResult
	if err := a.call(ctx, "/checksumfile", url.Values{"fileid": {id[1:]}}, &r); err != nil {
		return Checksum{}, err
	}
	if err := (apiResult{r.Result, r.ErrorString}).err(); err != nil {
		return Checksum{}, err
	}
	c := Checksum{Hash: r.Metadata.Hash, Size: r.Metadata.Size}
	switch { // Europe answers SHA-256 and SHA-1, the US SHA-1 and MD5
	case r.SHA256 != "":
		c.Sum = "sha256:" + r.SHA256
	case r.SHA1 != "":
		c.Sum = "sha1:" + r.SHA1
	}
	if c.Sum == "" || fmt.Sprint("f", r.Metadata.FileID) != id {
		return Checksum{}, errors.New("pcsindex: incomplete checksum answer")
	}
	return c, nil
}

// savedSum is a checksum kept in the index; it counts only while the file still has
// this hash and size.
type savedSum struct {
	Hash uint64 `json:"h"`
	Size int64  `json:"s"`
	Sum  string `json:"c"`
}

func (st *Store) saveSum(id string, s savedSum) error {
	v, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return st.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bSums).Put([]byte(id), v) })
}

// pruneSums drops the checksums of files that are gone or changed.
func (st *Store) pruneSums() error {
	return st.db.Update(func(tx *bolt.Tx) error {
		var old [][]byte
		b := tx.Bucket(bSums)
		_ = b.ForEach(func(k, v []byte) error {
			var s savedSum
			if it, ok := get(tx, string(k)); !ok || json.Unmarshal(v, &s) != nil || s.Hash != it.Hash || s.Size != it.Size {
				old = append(old, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range old {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// DupQuery asks for one page of groups, after starting or stopping the scan.
type DupQuery struct {
	Offset int    `json:"offset"`
	Scan   string `json:"scan"` // "", "start" or "stop"
}

// DupFile is one copy.
type DupFile struct {
	ID       string    `json:"id"`
	Remote   string    `json:"remote"`
	Modified time.Time `json:"modified"`
}

// DupGroup is a set of files with equal checksums, oldest first.
type DupGroup struct {
	Size      int64     `json:"size"`  // of one copy
	Extra     int64     `json:"extra"` // of every copy but one
	Files     []DupFile `json:"files"`
	MoreFiles int       `json:"more_files,omitempty"` // copies not listed
}

// DupScan is the progress of the checksum scan.
type DupScan struct {
	Running bool `json:"running"`
	Checked int  `json:"checked"`
	Skipped int  `json:"skipped"` // changed meanwhile, or pCloud refused
	Total   int  `json:"total"`
	// Stopped says why the last scan ended early: "stopped" (asked to), "limited"
	// (pCloud's rate limit), "login" (log-in refused) or "failed". "" otherwise.
	Stopped string `json:"stopped"`
}

// Duplicates is the answer. The rest is only meaningful when State is SearchReady.
type Duplicates struct {
	State      string     `json:"state"`
	Hashing    bool       `json:"hashing"` // pCloud's hashes are not listed yet
	Scan       DupScan    `json:"scan"`
	Unchecked  int        `json:"unchecked"` // possible copies without a checksum
	Unknown    int        `json:"unknown"`   // files without a hash, never compared
	Groups     []DupGroup `json:"groups"`    // most extra bytes first
	Total      int        `json:"total"`     // groups in all
	ExtraFiles int        `json:"extra_files"`
	ExtraSize  int64      `json:"extra_size"`
}

// dupCandidate is a file to ask a checksum for.
type dupCandidate struct {
	id    string
	hash  uint64
	size  int64
	extra int64
}

type dupResult struct {
	groups  []DupGroup // every group, files not capped
	todo    []dupCandidate
	unknown int
}

// duplicates groups the index by hash and size, then by checksum, in one read
// transaction. Files without a saved checksum are returned to be asked about.
func (st *Store) duplicates(ctx context.Context) (dupResult, error) {
	var res dupResult
	root := st.Root()
	type key struct {
		hash uint64
		size int64
	}
	err := st.db.View(func(tx *bolt.Tx) error {
		byKey := map[key][]string{}
		n := 0
		c := tx.Bucket(bItems).Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if n++; n%1024 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			var it struct { // Item without its time, which is slow to parse
				Folder bool   `json:"d"`
				Size   int64  `json:"s"`
				Hash   uint64 `json:"h"`
			}
			if json.Unmarshal(v, &it) != nil || it.Folder || it.Size <= 0 {
				continue
			}
			if it.Hash == 0 {
				res.unknown++
				continue
			}
			byKey[key{it.Hash, it.Size}] = append(byKey[key{it.Hash, it.Size}], string(k))
		}
		for k, ids := range byKey {
			if len(ids) < 2 {
				continue
			}
			if n++; n%64 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			files := make([]DupFile, 0, len(ids))
			for _, id := range ids {
				if p, ok := pathOf(tx, root, id); ok {
					it, _ := get(tx, id)
					files = append(files, DupFile{ID: id, Remote: p, Modified: it.Modified})
				}
			}
			if len(files) < 2 {
				continue
			}
			bySum := map[string][]DupFile{}
			for _, f := range files {
				var s savedSum
				if v := tx.Bucket(bSums).Get([]byte(f.ID)); v == nil || json.Unmarshal(v, &s) != nil || s.Hash != k.hash || s.Size != k.size {
					res.todo = append(res.todo, dupCandidate{f.ID, k.hash, k.size, k.size * int64(len(files)-1)})
					continue
				}
				bySum[s.Sum] = append(bySum[s.Sum], f)
			}
			for _, same := range bySum {
				if len(same) < 2 {
					continue
				}
				sort.Slice(same, func(i, j int) bool {
					if !same[i].Modified.Equal(same[j].Modified) {
						return same[i].Modified.Before(same[j].Modified)
					}
					return same[i].Remote < same[j].Remote
				})
				res.groups = append(res.groups, DupGroup{Size: k.size, Extra: k.size * int64(len(same)-1), Files: same})
			}
		}
		return nil
	})
	sort.Slice(res.groups, func(i, j int) bool {
		a, b := res.groups[i], res.groups[j]
		if a.Extra != b.Extra {
			return a.Extra > b.Extra
		}
		return a.Files[0].Remote < b.Files[0].Remote
	})
	sort.Slice(res.todo, func(i, j int) bool {
		a, b := res.todo[i], res.todo[j]
		if a.extra != b.extra {
			return a.extra > b.extra
		}
		if a.hash != b.hash {
			return a.hash < b.hash // a group's files together
		}
		return a.id < b.id
	})
	return res, err
}

// checksummer is the part of the API a scan needs.
type checksummer interface {
	Checksum(ctx context.Context, id string) (Checksum, error)
}

// dupScan is the one scan a drive runs at a time.
type dupScan struct {
	mu      sync.Mutex
	now     DupScan
	cancel  context.CancelFunc
	done    chan struct{}
	closed  bool      // the drive is shutting down
	blocked time.Time // no requests before this (rate limit)
	refused bool      // the log-in was refused: none until the drive restarts
}

// Duplicates answers from the index, or says why it cannot. Only a started scan
// asks pCloud, one file at a time.
func (f *Fs) Duplicates(ctx context.Context, q DupQuery) (Duplicates, error) {
	none := Duplicates{Groups: []DupGroup{}}
	if q.Offset < 0 || q.Scan != "" && q.Scan != "start" && q.Scan != "stop" {
		return none, errors.New("duplicates: bad request")
	}
	switch {
	case f.st == nil:
		none.State = SearchNone
		return none, nil
	case !f.st.Ready():
		none.State = SearchBuilding
		return none, nil
	}
	out := none
	out.State, out.Hashing = SearchReady, !f.st.Hashed()
	if q.Scan == "stop" {
		f.endScan(false)
	}
	if q.Scan == "start" && !out.Hashing {
		if err := f.startScan(ctx); err != nil {
			return none, err
		}
	}
	// Read before the results, so an answer that says "finished" has them all.
	f.dup.mu.Lock()
	out.Scan = f.dup.now
	f.dup.mu.Unlock()
	res, err := f.st.duplicates(ctx)
	if err != nil {
		return none, err
	}
	out.Unchecked, out.Unknown, out.Total = len(res.todo), res.unknown, len(res.groups)
	for i, g := range res.groups {
		out.ExtraFiles += len(g.Files) - 1
		out.ExtraSize += g.Extra
		if i < q.Offset || i >= q.Offset+dupGroupsPage {
			continue
		}
		if n := len(g.Files); n > dupFilesMax {
			g.Files, g.MoreFiles = g.Files[:dupFilesMax], n-dupFilesMax
		}
		out.Groups = append(out.Groups, g)
	}
	return out, nil
}

func (f *Fs) startScan(ctx context.Context) error {
	api, ok := f.api.(checksummer)
	if !ok {
		return errors.New("duplicates: checksums are not available")
	}
	d := &f.dup
	d.mu.Lock()
	defer d.mu.Unlock()
	// After a rate limit or a refused log-in, starting again sends nothing.
	if d.now.Running || d.closed || d.refused || time.Now().Before(d.blocked) {
		return nil
	}
	if err := f.st.pruneSums(); err != nil {
		return err
	}
	res, err := f.st.duplicates(ctx)
	if err != nil {
		return err
	}
	sctx, cancel := context.WithCancel(context.Background()) // outlives the request
	done := make(chan struct{})
	d.cancel, d.done, d.now = cancel, done, DupScan{Running: true, Total: len(res.todo)}
	go func() {
		defer close(done)
		defer cancel()
		why := f.scan(sctx, api, res.todo)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.now.Running, d.now.Stopped = false, why
		switch why {
		case "limited":
			d.blocked = time.Now().Add(rateLimitPause)
		case "login":
			d.refused = true
		}
	}()
	return nil
}

// scan asks for each candidate's checksum in turn and returns why it ended early.
func (f *Fs) scan(ctx context.Context, api checksummer, todo []dupCandidate) string {
	count := func(n *int) {
		f.dup.mu.Lock()
		*n++
		f.dup.mu.Unlock()
	}
	now := &f.dup.now
	fails := 0
	for _, c := range todo {
		if it, ok := f.st.item(c.id); !ok || it.Hash != c.hash || it.Size != c.size {
			count(&now.Skipped)
			continue
		}
		sum, err := api.Checksum(ctx, c.id)
		if ctx.Err() != nil {
			return "stopped"
		}
		var refused *refusedError
		switch {
		case errors.Is(err, ErrRateLimited):
			fs.Logf(nil, "duplicates: %v; the scan stops", err)
			return "limited"
		case errors.Is(err, ErrAuth):
			fs.Logf(nil, "duplicates: %v; the scan stops", err)
			return "login"
		case err == nil && sum.Hash == c.hash && sum.Size == c.size:
			if err := f.st.saveSum(c.id, savedSum{c.hash, c.size, sum.Sum}); err != nil {
				fs.Logf(nil, "duplicates: %v; the scan stops", err)
				return "failed"
			}
			fails = 0
			count(&now.Checked)
		case err == nil || errors.As(err, &refused): // changed since the listing, or gone
			fails = 0
			count(&now.Skipped)
		default:
			count(&now.Skipped)
			if fails++; fails == scanMaxFails {
				fs.Logf(nil, "duplicates: %v; the scan stops", err)
				return "failed"
			}
		}
		select {
		case <-ctx.Done():
			return "stopped"
		case <-time.After(checksumPause):
		}
	}
	return ""
}

// endScan stops a running scan and waits for it; closing allows no new one.
func (f *Fs) endScan(closing bool) {
	d := &f.dup
	d.mu.Lock()
	d.closed = d.closed || closing
	cancel, done := d.cancel, d.done
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (f *Fs) stopScan() { f.endScan(true) }
