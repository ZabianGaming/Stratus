package main

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/pcloudapi"
)

// trashView backs the dashboard's read-only "View trash" dialog (ADR-0017).
// It only calls trash_list: nothing is restored or deleted. pCloud has no
// paging for trash_list, so each Trash folder is fetched whole, cached, and
// handed to the dashboard a page at a time (the IPC reply is size-limited).
// A large trash can take longer than one IPC call may, so the fetch runs in
// the background and the dashboard polls until it answers {"loading":true}
// no more. One fetch at a time, at most one every trashMinGap.
type trashView struct {
	mu       sync.Mutex
	cache    map[uint64]cachedTrash
	fetching map[uint64]bool
	failed   map[uint64]error
	last     time.Time
	client   func() (*pcloudapi.Client, error)
}

type cachedTrash struct {
	at    time.Time
	items []pcloudapi.TrashItem
}

type trashEntry struct {
	Name     string    `json:"name"`
	Folder   bool      `json:"folder"`
	ID       uint64    `json:"id,omitempty"` // Trash folder id, for opening it
	Size     uint64    `json:"size,omitempty"`
	Modified time.Time `json:"modified,omitempty"`
}

const (
	trashCacheTTL = 5 * time.Minute
	trashMinGap   = 2 * time.Second
	trashPageMax  = 200
)

func newTrashView() *trashView {
	return &trashView{client: func() (*pcloudapi.Client, error) {
		cfg := loadSettings()
		c, err := apiClient(cfg, cfg.Remote)
		if err != nil {
			return nil, errors.New("sign in to pCloud first")
		}
		return c, nil
	}}
}

func (t *trashView) list(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Folder  uint64 `json:"folder"`
		Filter  string `json:"filter"`
		Sort    string `json:"sort"` // name (default), size, modified
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Refresh bool   `json:"refresh"`
	}
	if len(p) > 0 {
		if err := json.Unmarshal(p, &req); err != nil {
			return nil, err
		}
	}
	if req.Limit <= 0 || req.Limit > trashPageMax {
		req.Limit = trashPageMax
	}
	if req.Offset < 0 {
		req.Offset = 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cache == nil {
		t.cache, t.fetching, t.failed = map[uint64]cachedTrash{}, map[uint64]bool{}, map[uint64]error{}
	}
	if err, ok := t.failed[req.Folder]; ok && !req.Refresh {
		delete(t.failed, req.Folder)
		return nil, err
	}
	for id, old := range t.cache { // a big trash listing is large; keep it only while it is fresh
		if time.Since(old.at) > trashCacheTTL {
			delete(t.cache, id)
		}
	}
	c, ok := t.cache[req.Folder]
	stale := !ok || time.Since(c.at) > trashCacheTTL || (req.Refresh && time.Since(c.at) > trashMinGap)
	if t.fetching[req.Folder] || stale {
		if !t.fetching[req.Folder] && len(t.fetching) == 0 {
			api, err := t.client()
			if err != nil {
				return nil, err
			}
			delete(t.failed, req.Folder)
			t.fetching[req.Folder] = true
			go t.fetch(ctx, api, req.Folder)
		}
		return map[string]any{"folder": req.Folder, "loading": true}, nil
	}
	var files, folders int
	var bytes uint64
	match := make([]pcloudapi.TrashItem, 0, len(c.items))
	f := strings.ToLower(strings.TrimSpace(req.Filter))
	for _, it := range c.items {
		if it.IsFolder {
			folders++
		} else {
			files++
			bytes += it.Size
		}
		if f == "" || strings.Contains(strings.ToLower(it.Name), f) {
			match = append(match, it)
		}
	}
	sort.SliceStable(match, func(i, j int) bool {
		a, b := match[i], match[j]
		if a.IsFolder != b.IsFolder {
			return a.IsFolder
		}
		switch req.Sort {
		case "size":
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		case "modified":
			if ta, tb := a.ModifiedTime(), b.ModifiedTime(); !ta.Equal(tb) {
				return ta.After(tb)
			}
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	page := []trashEntry{}
	for i := req.Offset; i < len(match) && len(page) < req.Limit; i++ {
		it := match[i]
		e := trashEntry{Name: it.Name, Folder: it.IsFolder, Size: it.Size, Modified: it.ModifiedTime()}
		if it.IsFolder {
			e.ID, e.Size = it.FolderID, 0
		}
		page = append(page, e)
	}
	return map[string]any{"folder": req.Folder, "items": page, "offset": req.Offset, "matches": len(match),
		"files": files, "folders": folders, "bytes": bytes, "fetched": c.at}, nil
}

func (t *trashView) fetch(ctx context.Context, api *pcloudapi.Client, folder uint64) {
	t.mu.Lock()
	wait := trashMinGap - time.Since(t.last)
	t.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	md, err := api.TrashList(cctx, folder)
	cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = time.Now()
	delete(t.fetching, folder)
	if err != nil {
		if pcloudapi.IsNotFound(err) {
			err = errors.New("that folder is no longer in the trash")
		}
		t.failed[folder] = err
		return
	}
	t.cache[folder] = cachedTrash{at: time.Now(), items: md.Contents}
}
