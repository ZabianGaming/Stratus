// Package pcsindex keeps the Network Drive's saved index (fork P-14, ADR-0023): the
// metadata of every folder and file under a pCloud remote in a local bbolt file, so
// folder listings are answered on this PC. It never holds file contents.
package pcsindex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Item is one folder or file. IDs are rclone's pCloud IDs (f<N> files, d<N> folders);
// Name is as the wrapped remote lists it (already decoded).
type Item struct {
	ID       string    `json:"i"`
	Parent   string    `json:"p"`
	Folder   bool      `json:"d,omitempty"`
	Name     string    `json:"n"`
	Size     int64     `json:"s,omitempty"`
	Modified time.Time `json:"m"`
	Hash     uint64    `json:"h,omitempty"` // pCloud's content hash; 0 is unknown
}

// Event is one entry of pCloud's diff feed, reduced to what names the folders
// that changed. Kind is pCloud's event name (createfile, modifyfolder, …).
type Event struct {
	Kind       string
	ID, Parent string
}

// API is the part of pCloud's API the index uses (real implementation: api.go).
type API interface {
	Account(ctx context.Context) (string, error)
	DiffLast(ctx context.Context) (int64, error)
	Diff(ctx context.Context, from int64) (next int64, ev []Event, reset bool, err error)
}

var (
	bItems = []byte("items")    // ID → Item
	bKids  = []byte("children") // parent ID + "/" + name → ID
	bMeta  = []byte("meta")     // account, root, diffid, built, listed, hashed
	bSums  = []byte("sums")     // file ID → savedSum (duplicates.go)
)

// Store is an open index file. Paths are derived from parent links, never stored.
type Store struct {
	db      *bolt.DB
	account string
}

// Open opens the index at path for account. A file built for another account is
// wiped; a corrupt or unreadable file is set aside as path+".bad" and a fresh one
// started. A file held by another process is an error: the caller runs without it.
func Open(path, account string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	st, err := open(path, account)
	if err == nil || errors.Is(err, bolt.ErrTimeout) {
		return st, err
	}
	_ = os.Remove(path + ".bad")
	if rerr := os.Rename(path, path+".bad"); rerr != nil && !os.IsNotExist(rerr) {
		return nil, fmt.Errorf("index unreadable (%v) and cannot be set aside: %w", err, rerr)
	}
	return open(path, account)
}

func open(path, account string) (*Store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		m, err := tx.CreateBucketIfNotExists(bMeta)
		if err != nil {
			return err
		}
		if string(m.Get([]byte("account"))) != account {
			for _, b := range [][]byte{bItems, bKids, bMeta, bSums} {
				if err := tx.DeleteBucket(b); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
					return err
				}
			}
			if m, err = tx.CreateBucket(bMeta); err != nil {
				return err
			}
			if err := m.Put([]byte("account"), []byte(account)); err != nil {
				return err
			}
		}
		for _, b := range [][]byte{bItems, bKids, bSums} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, account: account}, nil
}

// Close closes the file.
func (st *Store) Close() error { return st.db.Close() }

func (st *Store) meta(key string) (v string) {
	_ = st.db.View(func(tx *bolt.Tx) error {
		v = string(tx.Bucket(bMeta).Get([]byte(key)))
		return nil
	})
	return v
}

// Ready reports whether a build finished for this account.
func (st *Store) Ready() bool { return st.meta("built") == "1" }

// Root is the ID of the folder the index starts at.
func (st *Store) Root() string { return st.meta("root") }

// DiffID is the feed position the index is current to.
func (st *Store) DiffID() int64 {
	n, _ := strconv.ParseInt(st.meta("diffid"), 10, 64)
	return n
}

// SetDiffID records the feed position.
func (st *Store) SetDiffID(id int64) error {
	return st.setMeta("diffid", strconv.FormatInt(id, 10))
}

func (st *Store) setMeta(key, v string) error {
	return st.db.Update(func(tx *bolt.Tx) error { return tx.Bucket(bMeta).Put([]byte(key), []byte(v)) })
}

// Hashed reports whether the last full listing kept content hashes. Versions before
// P-22 list without them and leave the mark of an older listing.
func (st *Store) Hashed() bool { return st.Ready() && st.meta("hashed") == st.meta("listed") }

func kidKey(parent, name string) []byte { return []byte(parent + "/" + name) }

func get(tx *bolt.Tx, id string) (Item, bool) {
	var it Item
	v := tx.Bucket(bItems).Get([]byte(id))
	if v == nil || json.Unmarshal(v, &it) != nil {
		return it, false
	}
	return it, true
}

func kids(tx *bolt.Tx, parent string) (out []Item) {
	prefix := []byte(parent + "/")
	c := tx.Bucket(bKids).Cursor()
	for k, v := c.Seek(prefix); k != nil && strings.HasPrefix(string(k), string(prefix)); k, v = c.Next() {
		if it, ok := get(tx, string(v)); ok {
			out = append(out, it)
		}
	}
	return out
}

func lookup(tx *bolt.Tx, root, p string) (Item, bool) {
	cur := Item{ID: root, Folder: true}
	if root == "" {
		return cur, false
	}
	if p == "" {
		return cur, true
	}
	for _, seg := range strings.Split(p, "/") {
		id := tx.Bucket(bKids).Get(kidKey(cur.ID, seg))
		if id == nil {
			return Item{}, false
		}
		it, ok := get(tx, string(id))
		if !ok {
			return Item{}, false
		}
		cur = it
	}
	return cur, true
}

func pathOf(tx *bolt.Tx, root, id string) (string, bool) {
	if id == root && root != "" {
		return "", true
	}
	var parts []string
	for depth := 0; depth < 4096; depth++ {
		it, ok := get(tx, id)
		if !ok {
			return "", false
		}
		parts = append(parts, it.Name)
		if it.Parent == root {
			for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
				parts[i], parts[j] = parts[j], parts[i]
			}
			return strings.Join(parts, "/"), true
		}
		id = it.Parent
	}
	return "", false
}

func (st *Store) item(id string) (it Item, ok bool) {
	_ = st.db.View(func(tx *bolt.Tx) error { it, ok = get(tx, id); return nil })
	return it, ok
}

// Lookup finds the item at a remote path ("" is the root folder).
func (st *Store) Lookup(p string) (it Item, ok bool) {
	root := st.Root()
	_ = st.db.View(func(tx *bolt.Tx) error { it, ok = lookup(tx, root, p); return nil })
	return it, ok
}

// Children lists a folder by remote path; false when the folder is not in the index.
func (st *Store) Children(dir string) (out []Item, ok bool) {
	root := st.Root()
	_ = st.db.View(func(tx *bolt.Tx) error {
		var d Item
		if d, ok = lookup(tx, root, dir); !ok || !d.Folder {
			ok = false
			return nil
		}
		out = kids(tx, d.ID)
		return nil
	})
	return out, ok
}

// PathOf is the remote path of an item; false when it is not in the index.
func (st *Store) PathOf(id string) (p string, ok bool) {
	root := st.Root()
	_ = st.db.View(func(tx *bolt.Tx) error { p, ok = pathOf(tx, root, id); return nil })
	return p, ok
}

// put writes an item, moving it if its parent or name changed and replacing any
// other item that held its name.
func put(tx *bolt.Tx, it Item) error {
	if old, ok := get(tx, it.ID); ok && (old.Parent != it.Parent || old.Name != it.Name) {
		if err := tx.Bucket(bKids).Delete(kidKey(old.Parent, old.Name)); err != nil {
			return err
		}
	}
	if other := tx.Bucket(bKids).Get(kidKey(it.Parent, it.Name)); other != nil && string(other) != it.ID {
		if err := removeTree(tx, string(other)); err != nil {
			return err
		}
	}
	v, err := json.Marshal(it)
	if err != nil {
		return err
	}
	if err := tx.Bucket(bItems).Put([]byte(it.ID), v); err != nil {
		return err
	}
	return tx.Bucket(bKids).Put(kidKey(it.Parent, it.Name), []byte(it.ID))
}

func removeTree(tx *bolt.Tx, id string) error {
	it, ok := get(tx, id)
	if !ok {
		return nil
	}
	if it.Folder {
		for _, k := range kids(tx, id) {
			if err := removeTree(tx, k.ID); err != nil {
				return err
			}
		}
	}
	if cur := tx.Bucket(bKids).Get(kidKey(it.Parent, it.Name)); string(cur) == id {
		if err := tx.Bucket(bKids).Delete(kidKey(it.Parent, it.Name)); err != nil {
			return err
		}
	}
	return tx.Bucket(bItems).Delete([]byte(id))
}

// ReplaceAll replaces the whole index in one transaction and marks it built.
func (st *Store) ReplaceAll(root string, items []Item, diffid int64) error {
	return st.db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bItems, bKids} {
			if err := tx.DeleteBucket(b); err != nil {
				return err
			}
			if _, err := tx.CreateBucket(b); err != nil {
				return err
			}
		}
		for _, it := range items {
			if err := put(tx, it); err != nil {
				return err
			}
		}
		m := tx.Bucket(bMeta)
		now := strconv.FormatInt(time.Now().Unix(), 10)
		for k, v := range map[string]string{"account": st.account, "root": root,
			"diffid": strconv.FormatInt(diffid, 10), "built": "1",
			"listed": now, "hashed": now} {
			if err := m.Put([]byte(k), []byte(v)); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReplaceChildren sets a folder's children in one transaction. A child folder whose
// ID is still listed keeps its subtree (a rename); vanished children are removed with
// their subtrees, and the paths of removed folders are returned.
func (st *Store) ReplaceChildren(parent string, items []Item) (gone []string, err error) {
	root := st.Root()
	err = st.db.Update(func(tx *bolt.Tx) error {
		keep := make(map[string]bool, len(items))
		for _, it := range items {
			keep[it.ID] = true
		}
		for _, old := range kids(tx, parent) {
			if keep[old.ID] {
				continue
			}
			if old.Folder {
				if p, ok := pathOf(tx, root, old.ID); ok {
					gone = append(gone, p)
				}
			}
			if err := removeTree(tx, old.ID); err != nil {
				return err
			}
		}
		for _, it := range items {
			it.Parent = parent
			if err := put(tx, it); err != nil {
				return err
			}
		}
		return nil
	})
	return gone, err
}

// Put adds or updates one item (moving it if its parent or name changed).
func (st *Store) Put(it Item) error {
	return st.db.Update(func(tx *bolt.Tx) error { return put(tx, it) })
}

// Remove removes an item and, for a folder, everything under it.
func (st *Store) Remove(id string) error {
	return st.db.Update(func(tx *bolt.Tx) error { return removeTree(tx, id) })
}
