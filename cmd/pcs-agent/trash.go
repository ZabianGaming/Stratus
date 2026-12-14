package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/dpapi"
	"pcloudsync/internal/pcloudapi"
)

// trashView backs the dashboard's read-only "View trash" dialog (ADR-0017).
//
// pCloud refuses trash_list for OAuth tokens (live, 2026-12-14: error 1000),
// so the owner signs in once with email and password. Only the resulting
// session token is kept, DPAPI-protected in the private creds directory, and
// it is used for nothing but trash_list. Signing out (here or of Stratus)
// revokes it on pCloud and deletes it.
//
// The view browses by location. pCloud cannot list a very large Trash root
// (live 2026-12-14: trash_list on folder 0 fails after 2 minutes with 5000,
// also with nofiles=1; its website uses the same call), so the view starts at
// the pCloud root and lists each live folder with showdeleted=1: its live
// subfolders (to look further) and the deleted items that were directly in
// it. Deleted folders open through trash_list, which works per folder.
// Neither call pages, so each folder is fetched whole in the background (an
// IPC call may last 30 s at most), cached for a few minutes and handed out a
// page at a time. One fetch at a time, at most one every trashMinGap; logins
// at most one every trashLoginGap, never retried.
type trashView struct {
	mu       sync.Mutex
	cache    map[trashKey]cachedTrash
	fetching map[trashKey]bool
	failed   map[trashKey]error
	last     time.Time
	tfa      *pendingTFA
	lastTry  time.Time
	job      *clearJob
	rec      func(kind, detail string)
	// account returns the API base and an OAuth client for the synced account.
	account func() (string, *pcloudapi.Client, error)
	store   sessionStore
}

// trashKey names a folder: a live folder (listed with its deleted items) or a
// deleted folder inside the Trash.
type trashKey struct {
	Trash bool
	ID    uint64
}

type pendingTFA struct {
	base, token string
	at          time.Time
}

type cachedTrash struct {
	at    time.Time
	items []pcloudapi.TrashItem
}

type trashEntry struct {
	Name     string    `json:"name"`
	Folder   bool      `json:"folder"`
	Deleted  bool      `json:"deleted"`
	ID       uint64    `json:"id,omitempty"` // folder id, for opening it
	Size     uint64    `json:"size,omitempty"`
	Modified time.Time `json:"modified,omitempty"`
}

type trashSession struct {
	Base   string `json:"base"`
	Auth   string `json:"auth"`
	UserID uint64 `json:"userid"`
}

// sessionStore keeps the trash session; the agent's is DPAPI on disk.
type sessionStore interface {
	load() (trashSession, error)
	save(trashSession) error
	remove()
}

var errTrashLogin = errors.New("sign in to view the trash")

const (
	trashCacheTTL = 5 * time.Minute
	trashMinGap   = 2 * time.Second
	trashLoginGap = 5 * time.Second
	trashPageMax  = 200
)

func newTrashView(rec journalRecorder) *trashView {
	return &trashView{
		rec: func(k, d string) { rec.Record(k, "", d) },
		account: func() (string, *pcloudapi.Client, error) {
			cfg := loadSettings()
			base, tok, err := apiBase(cfg, cfg.Remote)
			if err != nil {
				return "", nil, errors.New("sign in to pCloud first")
			}
			return base, pcloudapi.New(base, tok), nil
		},
		store: dpapiSession{},
	}
}

type dpapiSession struct{}

func (dpapiSession) path() (string, error) {
	s, err := credStore()
	if err != nil {
		return "", err
	}
	return filepath.Join(s.Dir(), "trash-session"), nil
}

func (d dpapiSession) load() (trashSession, error) {
	var ts trashSession
	p, err := d.path()
	if err != nil {
		return ts, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ts, errTrashLogin
	}
	plain, err := dpapi.Unprotect(b)
	if err != nil {
		return ts, errTrashLogin
	}
	if err := json.Unmarshal(plain, &ts); err != nil || ts.Auth == "" {
		return ts, errTrashLogin
	}
	return ts, nil
}

func (d dpapiSession) save(ts trashSession) error {
	p, err := d.path()
	if err != nil {
		return err
	}
	plain, _ := json.Marshal(ts)
	b, err := dpapi.Protect(plain)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (d dpapiSession) remove() {
	if p, err := d.path(); err == nil {
		os.Remove(p)
	}
}

func (t *trashView) init() {
	if t.cache == nil {
		t.cache, t.fetching, t.failed = map[trashKey]cachedTrash{}, map[trashKey]bool{}, map[trashKey]error{}
	}
}

func (t *trashView) list(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Folder  uint64 `json:"folder"`
		Trash   bool   `json:"trash"` // folder is a deleted folder (opened through the Trash)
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
	key := trashKey{Trash: req.Trash, ID: req.Folder}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	needsLogin := map[string]any{"needs_login": true}
	if err, ok := t.failed[key]; ok && !req.Refresh {
		delete(t.failed, key)
		if errors.Is(err, errTrashLogin) {
			needsLogin["expired"] = true
			return needsLogin, nil
		}
		return nil, err
	}
	for k, old := range t.cache { // keep listings only while they are fresh
		if time.Since(old.at) > trashCacheTTL {
			delete(t.cache, k)
		}
	}
	c, ok := t.cache[key]
	stale := !ok || time.Since(c.at) > trashCacheTTL || (req.Refresh && time.Since(c.at) > trashMinGap)
	if t.fetching[key] || stale {
		if !t.fetching[key] && len(t.fetching) == 0 {
			ts, err := t.store.load()
			if err != nil {
				return needsLogin, nil
			}
			api := pcloudapi.NewSession(ts.Base, ts.Auth)
			api.HTTP.Timeout = 3 * time.Minute
			delete(t.failed, key)
			t.fetching[key] = true
			go t.fetch(ctx, api, key)
		}
		return map[string]any{"folder": req.Folder, "loading": true}, nil
	}
	var files, folders, live int
	var bytes uint64
	match := make([]pcloudapi.TrashItem, 0, len(c.items))
	f := strings.ToLower(strings.TrimSpace(req.Filter))
	for _, it := range c.items {
		switch {
		case !it.IsDeleted:
			live++
		case it.IsFolder:
			folders++
		default:
			files++
			bytes += it.Size
		}
		if f == "" || strings.Contains(strings.ToLower(it.Name), f) {
			match = append(match, it)
		}
	}
	sort.SliceStable(match, func(i, j int) bool {
		a, b := match[i], match[j]
		if a.IsDeleted != b.IsDeleted {
			return a.IsDeleted // deleted items first; live folders are for looking further
		}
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
		e := trashEntry{Name: it.Name, Folder: it.IsFolder, Deleted: it.IsDeleted, ID: it.FileID, Size: it.Size, Modified: it.ModifiedTime()}
		if it.IsFolder {
			e.ID, e.Size = it.FolderID, 0
		}
		page = append(page, e)
	}
	return map[string]any{"folder": req.Folder, "trash": req.Trash, "items": page, "offset": req.Offset,
		"matches": len(match), "files": files, "folders": folders, "live": live, "bytes": bytes, "fetched": c.at}, nil
}

func (t *trashView) fetch(ctx context.Context, api *pcloudapi.Client, key trashKey) {
	t.mu.Lock()
	wait := trashMinGap - time.Since(t.last)
	t.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	var md pcloudapi.TrashItem
	var err error
	if key.Trash {
		md, err = api.TrashList(cctx, key.ID)
		for i := range md.Contents {
			md.Contents[i].IsDeleted = true // everything inside a deleted folder is deleted
		}
	} else {
		md, err = api.ListWithDeleted(cctx, key.ID)
		kept := md.Contents[:0]
		for _, it := range md.Contents {
			if it.IsDeleted || it.IsFolder { // live files are not trash
				kept = append(kept, it)
			}
		}
		md.Contents = kept
	}
	cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = time.Now()
	delete(t.fetching, key)
	var ae *pcloudapi.APIError
	switch {
	case err == nil:
		t.cache[key] = cachedTrash{at: time.Now(), items: md.Contents}
	case pcloudapi.IsLoginNeeded(err): // expired or signed out elsewhere
		t.store.remove()
		t.cache = map[trashKey]cachedTrash{}
		t.failed[key] = errTrashLogin
		t.rec("trash-login-expired", "the pCloud trash sign-in expired; sign in again to view the trash")
	case pcloudapi.IsNotFound(err):
		t.failed[key] = errors.New("that folder no longer exists")
	case errors.As(err, &ae) && ae.Code == 5000, errors.Is(err, context.DeadlineExceeded), strings.Contains(err.Error(), "Timeout"):
		t.failed[key] = errors.New("pCloud could not list this folder (it may be too large); try again later or open a folder inside it")
	default:
		t.failed[key] = err
	}
}

// login signs in for the trash view: {email, password}; when pCloud asks for
// a verification code (1022) the dashboard repeats {email, password, verify};
// when it asks for a two-factor code (2297) it sends {code}. The password is
// used for the request it came with and never stored or logged.
func (t *trashView) login(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
		Code     string `json:"code"`   // two-factor code (after {"tfa":true})
		Verify   string `json:"verify"` // verification code (after {"verify":true})
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	if time.Since(t.lastTry) < trashLoginGap {
		return nil, errors.New("wait a few seconds before trying again")
	}
	base, oauth, err := t.account()
	if err != nil {
		return nil, err
	}
	var s pcloudapi.Session
	lctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if code := strings.TrimSpace(req.Code); code != "" && req.Password == "" {
		if t.tfa == nil || time.Since(t.tfa.at) > 5*time.Minute {
			t.tfa = nil
			return nil, errors.New("the code request expired; enter your email and password again")
		}
		t.lastTry = time.Now()
		s, err = pcloudapi.TFALogin(lctx, t.tfa.base, t.tfa.token, code)
		if err != nil {
			return nil, loginError(err, true)
		}
		base, t.tfa = t.tfa.base, nil
	} else {
		if strings.TrimSpace(req.Email) == "" || req.Password == "" {
			return nil, errors.New("enter your pCloud email and password")
		}
		t.lastTry = time.Now()
		s, err = pcloudapi.SessionLogin(lctx, base, strings.TrimSpace(req.Email), req.Password, strings.TrimSpace(req.Verify))
		if errors.Is(err, pcloudapi.ErrVerifyCode) {
			if strings.TrimSpace(req.Verify) != "" {
				return nil, errors.New("pCloud did not accept that verification code")
			}
			t.rec("trash-login-code", "pCloud asked for a verification code for the trash sign-in")
			return map[string]any{"verify": true}, nil
		}
		var tf *pcloudapi.ErrTwoFactor
		if errors.As(err, &tf) {
			t.tfa = &pendingTFA{base: base, token: tf.Token, at: time.Now()}
			return map[string]any{"tfa": true}, nil
		}
		if err != nil {
			return nil, loginError(err, false)
		}
	}
	sess := pcloudapi.NewSession(base, s.Auth)
	// The session must belong to the account Stratus syncs.
	want, err := oauth.UserID(lctx)
	if err != nil || want == 0 || want != s.UserID {
		sess.Logout(lctx)
		if err != nil {
			return nil, err
		}
		return nil, errors.New("that is a different pCloud account from the one Stratus syncs; sign in with the same account")
	}
	if err := t.store.save(trashSession{Base: base, Auth: s.Auth, UserID: s.UserID}); err != nil {
		sess.Logout(lctx)
		return nil, err
	}
	t.cache, t.failed = map[trashKey]cachedTrash{}, map[trashKey]error{}
	t.rec("trash-login", "signed in to view the pCloud trash")
	return map[string]any{"ok": true}, nil
}

func loginError(err error, tfa bool) error {
	var ae *pcloudapi.APIError
	if !errors.As(err, &ae) {
		return err
	}
	switch {
	case ae.Code == 2000 && !tfa:
		return errors.New("wrong email or password")
	case ae.Code == 4000:
		return errors.New("too many sign-in attempts: pCloud blocks new ones for a while; try again later")
	case tfa || ae.Method == "userinfo" && ae.Code == 2064:
		return errors.New("pCloud did not accept that code: " + ae.Msg)
	}
	return err
}

// logout revokes the trash session on pCloud and deletes it. The local copy
// goes first, so a network failure still leaves nothing behind on this PC.
func (t *trashView) logout(ctx context.Context) (any, error) {
	t.mu.Lock()
	ts, err := t.store.load()
	t.store.remove()
	t.cache, t.failed, t.tfa = map[trashKey]cachedTrash{}, map[trashKey]error{}, nil
	t.mu.Unlock()
	if err == nil {
		lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := pcloudapi.NewSession(ts.Base, ts.Auth).Logout(lctx); err != nil && !pcloudapi.IsLoginNeeded(err) {
			t.rec("trash-logout", "trash sign-in deleted on this PC; pCloud did not confirm the sign-out: "+err.Error())
			return map[string]any{"ok": true}, nil
		}
		t.rec("trash-logout", "signed out of the pCloud trash view")
	}
	return map[string]any{"ok": true}, nil
}

// signedIn reports whether a trash session is stored.
func (t *trashView) signedIn() bool {
	_, err := t.store.load()
	return err == nil
}

var sessionShape = regexp.MustCompile(`^[A-Za-z0-9]{20,64}$`)

// webLogin takes the session of a sign-in on pCloud's website (the "pcauth"
// cookie, passed on by pcs-tray's sign-in window). It is kept only if pCloud
// confirms it and it belongs to the synced account. Malformed values are
// refused without contacting pCloud; attempts are spaced like password logins.
func (t *trashView) webLogin(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Auth string `json:"auth"`
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	if !sessionShape.MatchString(req.Auth) {
		return nil, errors.New("that is not a pCloud sign-in")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	if time.Since(t.lastTry) < trashLoginGap {
		return nil, errors.New("wait a few seconds before trying again")
	}
	t.lastTry = time.Now()
	base, oauth, err := t.account()
	if err != nil {
		return nil, err
	}
	lctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	sess := pcloudapi.NewSession(base, req.Auth)
	sess.MinInterval = 0
	got, err := sess.UserID(lctx)
	if err != nil {
		if pcloudapi.IsLoginNeeded(err) {
			return nil, errors.New("pCloud did not accept that sign-in")
		}
		return nil, err
	}
	want, err := oauth.UserID(lctx)
	if err != nil {
		return nil, err
	}
	if want == 0 || got != want {
		// Not the synced account. Leave that website session alone (it is the
		// owner's, not ours to end); just do not keep it.
		return nil, errors.New("that is a different pCloud account from the one Stratus syncs; sign in with the same account")
	}
	if err := t.store.save(trashSession{Base: base, Auth: req.Auth, UserID: got}); err != nil {
		return nil, err
	}
	t.cache, t.failed, t.tfa = map[trashKey]cachedTrash{}, map[trashKey]error{}, nil
	t.rec("trash-login", "signed in on pCloud's website to view the trash")
	return map[string]any{"ok": true}, nil
}

// clearJob permanently deletes chosen trash items in the background: a deleted
// folder can take minutes (93 s observed), longer than one IPC call may last.
type clearJob struct {
	Running bool         `json:"running"`
	Total   int          `json:"total"`
	Done    int          `json:"done"`
	Current string       `json:"current,omitempty"`
	Failed  []clearError `json:"failed"`
	Started time.Time    `json:"started"`
}

type clearError struct {
	Name  string `json:"name"`
	Error string `json:"error"`
}

const trashClearMax = trashPageMax

// clear permanently deletes items from the pCloud trash, on the owner's
// explicit {"confirm":true}. Two guards keep it to the trash:
//  1. Stratus: every item must be listed as deleted, with the same id and kind,
//     in the listing of that folder the dashboard is showing (cached, at most
//     trashCacheTTL old). Anything else is refused before contacting pCloud.
//     Folder id 0 (which would empty the whole trash) is never sent.
//  2. pCloud: trash_clear refuses items that are not in the trash (live: 2009
//     for a live file, 2005 for a live folder).
func (t *trashView) clear(ctx context.Context, p json.RawMessage) (any, error) {
	var req struct {
		Folder  uint64 `json:"folder"`
		Trash   bool   `json:"trash"`
		Confirm bool   `json:"confirm"`
		Items   []struct {
			ID     uint64 `json:"id"`
			Folder bool   `json:"folder"`
		} `json:"items"`
	}
	if err := json.Unmarshal(p, &req); err != nil {
		return nil, err
	}
	if !req.Confirm {
		return nil, errors.New("permanent deletion must be confirmed")
	}
	if len(req.Items) == 0 || len(req.Items) > trashClearMax {
		return nil, errors.New("choose between 1 and 200 items")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.init()
	if t.job != nil && t.job.Running {
		return nil, errors.New("a permanent delete is still running")
	}
	key := trashKey{Trash: req.Trash, ID: req.Folder}
	c, ok := t.cache[key]
	if !ok || time.Since(c.at) > trashCacheTTL {
		return nil, errors.New("this list is out of date; refresh it and choose again")
	}
	type target struct {
		name   string
		id     uint64
		folder bool
	}
	var targets []target
	seen := map[target]bool{}
	for _, it := range req.Items {
		var match *pcloudapi.TrashItem
		for i := range c.items {
			x := &c.items[i]
			if x.IsFolder == it.Folder && ((it.Folder && x.FolderID == it.ID) || (!it.Folder && x.FileID == it.ID)) {
				match = x
				break
			}
		}
		if it.ID == 0 || match == nil || !match.IsDeleted {
			return nil, errors.New("only items marked deleted in the list shown can be deleted permanently; nothing was deleted")
		}
		tg := target{name: match.Name, id: it.ID, folder: it.Folder}
		if !seen[tg] {
			seen[tg] = true
			targets = append(targets, tg)
		}
	}
	ts, err := t.store.load()
	if err != nil {
		return map[string]any{"needs_login": true}, nil
	}
	api := pcloudapi.NewSession(ts.Base, ts.Auth)
	api.HTTP.Timeout = 10 * time.Minute
	api.MinInterval = time.Second
	job := &clearJob{Running: true, Total: len(targets), Failed: []clearError{}, Started: time.Now()}
	t.job = job
	go func() {
		for _, tg := range targets {
			t.mu.Lock()
			job.Current = tg.name
			t.mu.Unlock()
			cctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
			err := api.TrashClear(cctx, tg.id, tg.folder)
			cancel()
			t.mu.Lock()
			job.Done++
			if err != nil {
				msg := err.Error()
				var ae *pcloudapi.APIError
				switch {
				case pcloudapi.IsNotFound(err):
					msg = "no longer in the trash"
				case errors.As(err, &ae) && ae.Code == 5000:
					msg = "pCloud could not delete it right now; try again later"
				}
				job.Failed = append(job.Failed, clearError{Name: tg.name, Error: msg})
			} else {
				kind := "file"
				if tg.folder {
					kind = "folder"
					delete(t.cache, trashKey{Trash: true, ID: tg.id})
				}
				t.rec("trash-cleared", "permanently deleted "+kind+" from the pCloud trash: "+tg.name)
			}
			stop := err != nil && pcloudapi.IsLoginNeeded(err)
			if stop {
				t.store.remove()
				job.Failed = append(job.Failed, clearError{Name: "", Error: "the trash sign-in expired; sign in again"})
			}
			t.mu.Unlock()
			if stop {
				break
			}
		}
		t.mu.Lock()
		job.Running, job.Current = false, ""
		delete(t.cache, key) // show the folder fresh
		t.mu.Unlock()
	}()
	return t.jobStatus(), nil
}

// clearStatus reports the current or last permanent delete.
func (t *trashView) clearStatus() (any, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.jobStatus(), nil
}

func (t *trashView) jobStatus() any {
	if t.job == nil {
		return map[string]any{"running": false}
	}
	j := *t.job
	j.Failed = append([]clearError{}, t.job.Failed...)
	return j
}
