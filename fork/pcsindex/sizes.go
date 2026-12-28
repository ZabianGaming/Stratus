package pcsindex

import (
	"context"
	"encoding/json"
	"sort"

	bolt "go.etcd.io/bbolt"
)

// Fork P-21 (ADR-0026): what each folder holds in total, added up from the saved
// index. It reads only the local file and never asks pCloud.

// maxSizeRows is how many of a folder's largest items one answer lists.
const maxSizeRows = 200

// SizeRow is one file, or one folder with everything in it.
type SizeRow struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Folder  bool   `json:"folder,omitempty"`
	Size    int64  `json:"size"`
	Files   int    `json:"files,omitempty"`   // in a folder, at any depth
	Folders int    `json:"folders,omitempty"` // in a folder, at any depth
}

// Sizes is the answer for one folder. The numbers are only meaningful when State
// is SearchReady and Gone is false. Items and the rest add up to Total.
type Sizes struct {
	State     string    `json:"state"`
	Gone      bool      `json:"gone,omitempty"` // the folder is not in the index (any more)
	Remote    string    `json:"remote"`         // the folder's path, "" for the top
	Total     SizeRow   `json:"total"`
	Items     []SizeRow `json:"items"` // largest first
	RestItems int       `json:"rest_items"`
	RestSize  int64     `json:"rest_size"`
}

// Sizes adds up the folder with the given ID ("" is the top) and lists what is
// directly in it. One read transaction, so every number is from the same moment.
func (st *Store) Sizes(ctx context.Context, id string) (Sizes, error) {
	res := Sizes{State: SearchReady, Items: []SizeRow{}}
	root := st.Root()
	if id == "" {
		id = root
	}
	err := st.db.View(func(tx *bolt.Tx) error {
		totals := map[string]*SizeRow{root: {ID: root, Folder: true}}
		parents := map[string]string{}
		own := map[string]*SizeRow{} // the files directly in each folder
		var rows []SizeRow
		n := 0
		c := tx.Bucket(bItems).Cursor()
		for k, v := c.First(); k != nil; k, v = c.Next() {
			if n++; n%1024 == 0 && ctx.Err() != nil {
				return ctx.Err()
			}
			var it struct { // Item without its time, which is slow to parse
				Parent string `json:"p"`
				Folder bool   `json:"d"`
				Name   string `json:"n"`
				Size   int64  `json:"s"`
			}
			if json.Unmarshal(v, &it) != nil {
				continue
			}
			key := string(k)
			row := SizeRow{ID: key, Name: it.Name, Folder: it.Folder}
			if it.Folder {
				if key == root {
					continue
				}
				parents[key] = it.Parent
				t := row
				totals[key] = &t
			} else {
				row.Size = max(it.Size, 0)
				o := own[it.Parent]
				if o == nil {
					o = &SizeRow{}
					own[it.Parent] = o
				}
				o.Size += row.Size
				o.Files++
			}
			if it.Parent == id {
				rows = append(rows, row)
			}
		}
		// Add each folder to itself and every folder above it. One that does not
		// lead to the top (a missing parent, or a loop) counts nowhere.
		up := func(f string) (chain []string, ok bool) {
			for len(chain) <= len(parents) {
				chain = append(chain, f)
				if f == root {
					return chain, true
				}
				if f, ok = parents[f]; !ok {
					return nil, false
				}
			}
			return nil, false
		}
		for f := range totals {
			chain, ok := up(f)
			if !ok {
				continue
			}
			o := own[f]
			if o == nil {
				o = &SizeRow{}
			}
			for i, a := range chain {
				t := totals[a]
				t.Size += o.Size
				t.Files += o.Files
				if i > 0 {
					t.Folders++
				}
			}
		}
		if _, ok := up(id); !ok {
			res.Gone = true
			return nil
		}
		res.Remote, _ = pathOf(tx, root, id)
		res.Total = *totals[id]
		for i := range rows {
			if rows[i].Folder {
				rows[i] = *totals[rows[i].ID]
			}
		}
		sort.Slice(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.Size != b.Size {
				return a.Size > b.Size
			}
			if a.Name != b.Name {
				return a.Name < b.Name
			}
			return a.ID < b.ID
		})
		for i, r := range rows {
			if i < maxSizeRows {
				res.Items = append(res.Items, r)
			} else {
				res.RestItems++
				res.RestSize += r.Size
			}
		}
		return nil
	})
	return res, err
}

// Sizes answers from the index, or says why there is none. It never lists pCloud.
func (f *Fs) Sizes(ctx context.Context, id string) (Sizes, error) {
	switch {
	case f.st == nil:
		return Sizes{State: SearchNone, Items: []SizeRow{}}, nil
	case !f.st.Ready():
		return Sizes{State: SearchBuilding, Items: []SizeRow{}}, nil
	}
	return f.st.Sizes(ctx, id)
}
