// Package pcloudfake is an in-memory pCloud API subset for tests.
package pcloudfake

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"time"
)

// Cloud is an in-memory pCloud subset with the semantics proven live in
// Phase 0: createfolder is atomic and returns 2004 when the name exists.
type Cloud struct {
	mu      sync.Mutex
	nextID  uint64
	folders map[uint64]*folder
	Now     func() time.Time
	Calls   map[string]int
	Drop    map[string]int // method -> number of responses to drop after applying
	Token   string
	Trash   map[uint64][]map[string]any // trash folder id -> its listed contents
	// Deleted lists the deleted items listfolder shows in a live folder with
	// showdeleted=1 (live: the trash root itself can be too big to list).
	Deleted map[uint64][]map[string]any
	Cleared [][2]uint64 // trash_clear calls: {fileid, folderid}
	// ClearGate, when set before the server runs, holds each trash_clear until
	// a value is received (tests of work queued meanwhile).
	ClearGate chan struct{}

	// Change feed (diff). Events are appended by Event and by createfolder;
	// diff with block=1 waits up to BlockFor for one after the position.
	events   []map[string]any
	changed  chan struct{} // closed and replaced on each event
	BlockFor time.Duration
	// DiffError, when non-zero, is the result code of the next diff replies
	// (DiffErrors of them; 0 means one).
	DiffError  int
	DiffErrors int

	// Password login, as observed live (2026-12-14): trash_list refuses the
	// OAuth token (1000) and accepts only a session "auth" from userinfo.
	UserID   uint64
	Email    string
	Password string
	TFACode  string // non-empty: the account uses two-factor sign-in
	// VerifyCode non-empty: password sign-ins need this code (live: 1022).
	VerifyCode string
	Sessions   map[string]bool // live session tokens
	// Info: extra userinfo fields (email, premium, quota...).
	Info     map[string]any
	nextSess int
}

type folder struct {
	id, parent uint64
	name       string
	created    time.Time
}

// New returns the fake and a running server; callers close the server.
func New() (*Cloud, *httptest.Server) {
	f := &Cloud{nextID: 100, folders: map[uint64]*folder{0: {id: 0, name: "/"}},
		Now: time.Now, Calls: map[string]int{}, Drop: map[string]int{}, Token: "good",
		changed: make(chan struct{}), BlockFor: 200 * time.Millisecond}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	return f, srv
}

func (f *Cloud) child(parent uint64, name string) *folder {
	for _, c := range f.folders {
		if c.parent == parent && c.name == name && c.id != 0 {
			return c
		}
	}
	return nil
}

func (f *Cloud) meta(c *folder, withContents bool) map[string]any {
	m := map[string]any{"folderid": c.id, "parentfolderid": c.parent, "name": c.name, "isfolder": true,
		"created": c.created.UTC().Format(time.RFC1123Z)}
	if withContents {
		var kids []any
		for _, k := range f.folders {
			if k.parent == c.id && k.id != 0 {
				kids = append(kids, f.meta(k, false))
			}
		}
		m["contents"] = kids
	}
	return m
}

func (f *Cloud) deleteTree(id uint64) {
	for _, c := range f.folders {
		if c.parent == id && c.id != 0 {
			f.deleteTree(c.id)
		}
	}
	delete(f.folders, id)
}

// Event appends a change-feed event (for example "createfile" with
// {"fileid": 9, "parentfolderid": 5}) and wakes waiting diff requests.
func (f *Cloud) Event(kind string, meta map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.event(kind, meta)
}

func (f *Cloud) event(kind string, meta map[string]any) {
	f.events = append(f.events, map[string]any{"event": kind, "diffid": len(f.events) + 1, "metadata": meta})
	close(f.changed)
	f.changed = make(chan struct{})
}

// serveDiff answers diff: last=0 gives the current position; diffid with
// block=1 waits (without holding the lock) for events after it.
func (f *Cloud) serveDiff(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.Calls["diff"]++
	if r.Header.Get("Authorization") != "Bearer "+f.Token {
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"result": 2094, "error": "Invalid 'access_token' provided."})
		return
	}
	if f.DiffError != 0 {
		code := f.DiffError
		if f.DiffErrors--; f.DiffErrors <= 0 {
			f.DiffError, f.DiffErrors = 0, 0
		}
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"result": code, "error": "test fake: diff error"})
		return
	}
	q := r.URL.Query()
	if q.Get("last") == "0" {
		pos := len(f.events)
		f.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"result": 0, "diffid": pos, "entries": []any{}})
		return
	}
	from, _ := strconv.Atoi(q.Get("diffid"))
	for {
		if len(f.events) > from {
			out := append([]map[string]any{}, f.events[from:]...)
			pos := len(f.events)
			f.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"result": 0, "diffid": pos, "entries": out})
			return
		}
		ch, wait := f.changed, f.BlockFor
		f.mu.Unlock()
		select {
		case <-ch:
			f.mu.Lock()
		case <-time.After(wait):
			json.NewEncoder(w).Encode(map[string]any{"result": 0, "diffid": from, "entries": []any{}})
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (f *Cloud) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/diff" {
		f.serveDiff(w, r)
		return
	}
	if r.URL.Path == "/trash_clear" && f.ClearGate != nil {
		<-f.ClearGate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	method := r.URL.Path[1:]
	f.Calls[method]++
	w.Header().Set("Date", f.Now().UTC().Format(http.TimeFormat))
	out := map[string]any{"result": 0}
	write := func() {
		if f.Drop[method] > 0 {
			f.Drop[method]--
			hj, _ := w.(http.Hijacker)
			c, _, _ := hj.Hijack()
			c.Close()
			return
		}
		json.NewEncoder(w).Encode(out)
	}
	if r.URL.Query().Get("auth") != "" || r.URL.Query().Get("password") != "" {
		out = map[string]any{"result": 9999, "error": "test fake: secrets must not be in the URL"}
		write()
		return
	}
	r.ParseForm()
	newSession := func() {
		f.nextSess++
		a := "sess-" + strconv.Itoa(f.nextSess)
		if f.Sessions == nil {
			f.Sessions = map[string]bool{}
		}
		f.Sessions[a] = true
		out["auth"], out["userid"] = a, f.UserID
	}
	switch {
	case method == "userinfo" && r.PostForm.Get("username") != "":
		if r.PostForm.Get("username") != f.Email || r.PostForm.Get("password") != f.Password {
			out = map[string]any{"result": 2000, "error": "Log in failed."}
		} else if f.VerifyCode != "" && r.PostForm.Get("code") == "" {
			out = map[string]any{"result": 1022, "error": "Please provide 'code'."}
		} else if f.VerifyCode != "" && r.PostForm.Get("code") != f.VerifyCode {
			out = map[string]any{"result": 2064, "error": "Invalid code."}
		} else if f.TFACode != "" {
			out = map[string]any{"result": 2297, "error": "Two-factor authentication required.", "token": "tfa-token"}
		} else {
			newSession()
		}
		write()
		return
	case method == "tfa_login":
		if r.PostForm.Get("token") != "tfa-token" || r.PostForm.Get("code") != f.TFACode {
			out = map[string]any{"result": 2064, "error": "Invalid code."}
		} else {
			newSession()
		}
		write()
		return
	}
	session := r.Method == http.MethodPost && f.Sessions[r.PostForm.Get("auth")]
	if !session && r.PostForm.Get("auth") != "" {
		out = map[string]any{"result": 2000, "error": "Log in failed."} // expired or signed out
		write()
		return
	}
	if !session && r.Header.Get("Authorization") != "Bearer "+f.Token {
		out = map[string]any{"result": 2094, "error": "Invalid 'access_token' provided."}
		write()
		return
	}
	if method == "userinfo" {
		out["userid"] = f.UserID
		for k, v := range f.Info {
			out[k] = v
		}
		write()
		return
	}
	if method == "logout" && session {
		delete(f.Sessions, r.PostForm.Get("auth"))
		write()
		return
	}
	if method == "trash_clear" {
		if !session {
			out = map[string]any{"result": 1000, "error": "Log in required."}
			write()
			return
		}
		fid, _ := strconv.ParseUint(r.Form.Get("fileid"), 10, 64)
		did, _ := strconv.ParseUint(r.Form.Get("folderid"), 10, 64)
		f.Cleared = append(f.Cleared, [2]uint64{fid, did})
		found := false
		// Deleted items where they were deleted, and items inside deleted
		// folders (listed through trash_list).
		for _, m := range []map[uint64][]map[string]any{f.Deleted, f.Trash} {
			for parent, items := range m {
				for i, it := range items {
					if (fid != 0 && toU(it["fileid"]) == fid) || (did != 0 && toU(it["folderid"]) == did && it["isfolder"] == true) {
						m[parent] = append(items[:i:i], items[i+1:]...)
						found = true
						break
					}
				}
			}
		}
		if !found && did != 0 {
			out = map[string]any{"result": 2005, "error": "Directory does not exist."}
		} else if !found {
			out = map[string]any{"result": 2009, "error": "File not found."}
		}
		write()
		return
	}
	if method == "trash_list" {
		id, _ := strconv.ParseUint(r.Form.Get("folderid"), 10, 64)
		items, ok := f.Trash[id]
		if !session {
			out = map[string]any{"result": 1000, "error": "Log in required."}
		} else if !ok && id != 0 {
			out = map[string]any{"result": 2005, "error": "Directory does not exist."}
		} else {
			out["metadata"] = map[string]any{"name": "/", "folderid": id, "isfolder": true, "isdeleted": true, "contents": items}
		}
		write()
		return
	}
	isWrite := method != "listfolder"
	if isWrite && r.Method != http.MethodPost {
		out = map[string]any{"result": 9999, "error": "test fake: writes must be POST"}
		write()
		return
	}
	id, _ := strconv.ParseUint(r.Form.Get("folderid"), 10, 64)
	name := r.Form.Get("name")
	cur, ok := f.folders[id]
	if !ok {
		out = map[string]any{"result": 2005, "error": "Directory does not exist."}
		write()
		return
	}
	switch method {
	case "createfolder", "createfolderifnotexists":
		if c := f.child(id, name); c != nil {
			if method == "createfolder" {
				out = map[string]any{"result": 2004, "error": "File or folder alredy exists."}
			} else {
				out["metadata"] = f.meta(c, false)
			}
			break
		}
		f.nextID++
		c := &folder{id: f.nextID, parent: id, name: name, created: f.Now()}
		f.folders[c.id] = c
		out["metadata"] = f.meta(c, false)
		f.event("createfolder", f.meta(c, false))
	case "listfolder":
		md := f.meta(cur, true)
		if r.Form.Get("showdeleted") == "1" {
			contents, _ := md["contents"].([]any)
			for _, d := range f.Deleted[id] {
				d["isdeleted"] = true
				contents = append(contents, d)
			}
			md["contents"] = contents
		}
		out["metadata"] = md
	case "deletefolderrecursive":
		f.deleteTree(id)
	case "renamefolder":
		cur.name = r.Form.Get("toname")
		out["metadata"] = f.meta(cur, false)
	default:
		out = map[string]any{"result": 9998, "error": "test fake: unsupported " + method}
	}
	write()
}

// Lock runs fn with the fake's state locked (for test-side mutation).
func (f *Cloud) Lock(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

// Count returns how many calls of method were made.
func (f *Cloud) Count(method string) int { f.mu.Lock(); defer f.mu.Unlock(); return f.Calls[method] }

// Children returns the names of folder id's children.
func (f *Cloud) Children(id uint64) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.folders {
		if c.parent == id && c.id != 0 {
			out = append(out, c.name)
		}
	}
	return out
}

// Find returns the id of the first folder named name.
func (f *Cloud) Find(name string) (uint64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.folders {
		if c.name == name && c.id != 0 {
			return c.id, true
		}
	}
	return 0, false
}

func toU(v any) uint64 {
	switch n := v.(type) {
	case int:
		return uint64(n)
	case uint64:
		return n
	case float64:
		return uint64(n)
	}
	return 0
}
