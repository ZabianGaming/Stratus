// Package pcloudapi is the agent's minimal direct pCloud client, used only for
// operations rclone does not expose with the needed semantics (the atomic
// createfolder lease, ADR-0008). Rules from Phase 0: the token travels only in
// the Authorization header; writes are POST; requests are paced through one
// shared interval so the agent never bursts (bursts and invalid-token traffic
// trigger pCloud IP blocks). The client never retries: callers own pacing.
package pcloudapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type APIError struct {
	Method string
	Code   int
	Msg    string
	body   []byte // the reply, for errors that carry data (2297's login token)
}

func (e *APIError) Error() string {
	return fmt.Sprintf("pcloud %s: %s (%d)", e.Method, e.Msg, e.Code)
}

func code(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return 0
}

// IsExists: 2004, the name is taken (the lease is held).
func IsExists(err error) bool { return code(err) == 2004 }

// IsLoginNeeded: 1000 log in required, 2000 log in failed (a session that
// expired or was signed out elsewhere).
func IsLoginNeeded(err error) bool { c := code(err); return c == 1000 || c == 2000 }

// IsNotFound: 2005 directory / 2009 file does not exist.
func IsNotFound(err error) bool { c := code(err); return c == 2005 || c == 2009 }

type Folder struct {
	ID         uint64    `json:"folderid"`
	Parent     uint64    `json:"parentfolderid"`
	Name       string    `json:"name"`
	Created    string    `json:"created"`
	Contents   []Folder  `json:"contents"`
	IsFolder   bool      `json:"isfolder"`
	ServerTime time.Time `json:"-"`
}

// CreatedTime parses pCloud's RFC 1123 timestamp.
func (f Folder) CreatedTime() time.Time {
	t, _ := time.Parse(time.RFC1123Z, f.Created)
	return t
}

type Client struct {
	base        string
	token       string
	session     bool // token is a password-login session ("auth"), sent in a POST body
	HTTP        *http.Client
	MinInterval time.Duration
	mu          sync.Mutex
	last        time.Time
}

// NewSession is a client for a password-login session token (SessionLogin).
// pCloud accepts such tokens only as the "auth" parameter, so every request
// is a POST with the token in the form body, never in the URL.
func NewSession(base, auth string) *Client {
	c := New(base, auth)
	c.session = true
	return c
}

// New: base is "https://api.pcloud.com" or "https://eapi.pcloud.com".
func New(base, token string) *Client {
	return &Client{base: base, token: token, HTTP: &http.Client{Timeout: 60 * time.Second},
		MinInterval: 300 * time.Millisecond}
}

func (c *Client) pace(ctx context.Context) error {
	c.mu.Lock()
	wait := c.MinInterval - time.Since(c.last)
	if wait < 0 {
		wait = 0
	}
	c.last = time.Now().Add(wait)
	c.mu.Unlock()
	if wait == 0 {
		return nil
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) call(ctx context.Context, method string, write bool, params url.Values) (Folder, error) {
	var md Folder
	date, err := c.do(ctx, method, write, params, &md)
	if err != nil {
		return Folder{}, err
	}
	md.ServerTime = date
	return md, nil
}

// do sends one paced request and decodes the "metadata" member into out. It
// returns the server's Date header.
func (c *Client) do(ctx context.Context, method string, write bool, params url.Values, out any) (time.Time, error) {
	body, date, err := c.send(ctx, method, write, params)
	if err != nil {
		return time.Time{}, err
	}
	var md struct {
		Metadata json.RawMessage `json:"metadata"`
	}
	json.Unmarshal(body, &md)
	if len(md.Metadata) > 0 {
		if err := json.Unmarshal(md.Metadata, out); err != nil {
			return time.Time{}, fmt.Errorf("pcloud %s: bad metadata: %w", method, err)
		}
	}
	return date, nil
}

// send makes one paced request and returns the body of a successful reply.
func (c *Client) send(ctx context.Context, method string, write bool, params url.Values) ([]byte, time.Time, error) {
	return c.sendWith(ctx, c.HTTP, method, write, params)
}

func (c *Client) sendWith(ctx context.Context, hc *http.Client, method string, write bool, params url.Values) ([]byte, time.Time, error) {
	if err := c.pace(ctx); err != nil {
		return nil, time.Time{}, err
	}
	var req *http.Request
	var err error
	if c.session {
		form := url.Values{}
		for k, v := range params {
			form[k] = v
		}
		form.Set("auth", c.token)
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+method, strings.NewReader(form.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		verb := http.MethodGet
		if write {
			verb = http.MethodPost
		}
		req, err = http.NewRequestWithContext(ctx, verb, c.base+"/"+method+"?"+params.Encode(), nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	return doRequest(hc, req, method)
}

// doRequest runs req and checks pCloud's "result" code.
func doRequest(hc *http.Client, req *http.Request, method string) ([]byte, time.Time, error) {
	resp, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL from the message; it never holds the token, but keep logs lean
		}
		return nil, time.Time{}, fmt.Errorf("pcloud %s: transport: %w", method, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("pcloud %s: transport: %w", method, err)
	}
	var head struct {
		Result int    `json:"result"`
		Error  string `json:"error"`
	}
	if err := json.Unmarshal(body, &head); err != nil {
		return nil, time.Time{}, fmt.Errorf("pcloud %s: bad response (HTTP %d): %w", method, resp.StatusCode, err)
	}
	if head.Result != 0 {
		return nil, time.Time{}, &APIError{Method: method, Code: head.Result, Msg: head.Error, body: body}
	}
	date, _ := http.ParseTime(resp.Header.Get("Date"))
	return body, date, nil
}

func id(v uint64) url.Values { return url.Values{"folderid": {strconv.FormatUint(v, 10)}} }

func (c *Client) CreateFolder(ctx context.Context, parent uint64, name string) (Folder, error) {
	p := id(parent)
	p.Set("name", name)
	return c.call(ctx, "createfolder", true, p)
}

func (c *Client) EnsureFolder(ctx context.Context, parent uint64, name string) (Folder, error) {
	p := id(parent)
	p.Set("name", name)
	return c.call(ctx, "createfolderifnotexists", true, p)
}

func (c *Client) ListFolder(ctx context.Context, folder uint64) (Folder, error) {
	return c.call(ctx, "listfolder", false, id(folder))
}

// Subfolders lists folder's direct subfolders (no files): the cheap way to
// learn a folder's parent and its children's IDs.
func (c *Client) Subfolders(ctx context.Context, folder uint64) (Folder, error) {
	p := id(folder)
	p.Set("nofiles", "1")
	return c.call(ctx, "listfolder", false, p)
}

// Change feed (ADR-0020).

// DiffEntry is one change-feed event. Only the fields the feed needs.
type DiffEntry struct {
	Event string   `json:"event"`
	Meta  DiffMeta `json:"metadata"`
}

type DiffMeta struct {
	FolderID       uint64 `json:"folderid"`
	ParentFolderID uint64 `json:"parentfolderid"`
	FileID         uint64 `json:"fileid"`
	IsFolder       bool   `json:"isfolder"`
	Name           string `json:"name"`
}

// ErrNoChange: a long-poll ended without events (normal; ask again).
var ErrNoChange = errors.New("pcloud diff: no change")

// DiffWait bounds one long-poll (pCloud holds a blocking diff open while
// nothing changes).
var DiffWait = 90 * time.Second

type diffReply struct {
	DiffID  int64       `json:"diffid"`
	Entries []DiffEntry `json:"entries"`
}

// DiffLast returns the feed's current position.
func (c *Client) DiffLast(ctx context.Context) (int64, error) {
	body, _, err := c.send(ctx, "diff", false, url.Values{"last": {"0"}})
	if err != nil {
		return 0, err
	}
	var r diffReply
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, fmt.Errorf("pcloud diff: bad reply: %w", err)
	}
	return r.DiffID, nil
}

// Diff waits for the events after position from and returns them with the
// new position. When the wait ends with nothing, it returns ErrNoChange.
func (c *Client) Diff(ctx context.Context, from int64) (int64, []DiffEntry, error) {
	wctx, cancel := context.WithTimeout(ctx, DiffWait)
	defer cancel()
	hc := &http.Client{Transport: c.HTTP.Transport} // no overall timeout: wctx bounds the wait
	body, _, err := c.sendWith(wctx, hc, "diff", false, url.Values{"diffid": {strconv.FormatInt(from, 10)}, "block": {"1"}})
	if err != nil {
		if ctx.Err() == nil && wctx.Err() != nil {
			return from, nil, ErrNoChange
		}
		return from, nil, err
	}
	var r diffReply
	if err := json.Unmarshal(body, &r); err != nil {
		return from, nil, fmt.Errorf("pcloud diff: bad reply: %w", err)
	}
	if len(r.Entries) == 0 {
		if r.DiffID == 0 {
			r.DiffID = from
		}
		return r.DiffID, nil, ErrNoChange
	}
	return r.DiffID, r.Entries, nil
}

func (c *Client) RenameFolder(ctx context.Context, folder uint64, toname string) (Folder, error) {
	p := id(folder)
	p.Set("toname", toname)
	return c.call(ctx, "renamefolder", true, p)
}

// DeleteFolderRecursive deletes by id, so it can never hit a newer folder
// that reuses the same name.
func (c *Client) DeleteFolderRecursive(ctx context.Context, folder uint64) error {
	_, err := c.call(ctx, "deletefolderrecursive", true, id(folder))
	return err
}

// TrashItem is one entry of pCloud's Trash (trash_list). FolderID is the
// folder's id inside the Trash; OrigParent is where it was before deletion.
type TrashItem struct {
	Name       string      `json:"name"`
	IsFolder   bool        `json:"isfolder"`
	FolderID   uint64      `json:"folderid"`
	FileID     uint64      `json:"fileid"`
	Size       uint64      `json:"size"`
	Modified   string      `json:"modified"`
	OrigParent uint64      `json:"origparentfolderid"`
	IsDeleted  bool        `json:"isdeleted"`
	Contents   []TrashItem `json:"contents"`
}

// ModifiedTime parses pCloud's RFC 1123 timestamp.
func (t TrashItem) ModifiedTime() time.Time {
	v, _ := time.Parse(time.RFC1123Z, t.Modified)
	return v
}

// ListWithDeleted lists a live folder one level deep including the deleted
// items that were directly inside it (listfolder showdeleted=1). Read only.
func (c *Client) ListWithDeleted(ctx context.Context, folder uint64) (TrashItem, error) {
	p := id(folder)
	p.Set("showdeleted", "1")
	var md TrashItem
	_, err := c.do(ctx, "listfolder", false, p, &md)
	return md, err
}

// TrashClear permanently deletes one item from the Trash: a file (folder
// false) or a deleted folder with everything in it. Folder 0 would empty the
// whole Trash and is refused here. pCloud itself refuses items that are not
// in the Trash (live 2026-12-14: 2009 for a live file, 2005 for a live
// folder). A large Trash makes folder deletes slow (93 s observed).
func (c *Client) TrashClear(ctx context.Context, itemID uint64, folder bool) error {
	if itemID == 0 {
		return errors.New("refusing to empty the whole trash")
	}
	p := url.Values{"fileid": {strconv.FormatUint(itemID, 10)}}
	if folder {
		p = id(itemID)
	}
	_, _, err := c.send(ctx, "trash_clear", true, p)
	return err
}

// TrashList lists one folder of the Trash (0 is its root), one level deep.
// Read only: it never restores or deletes anything.
func (c *Client) TrashList(ctx context.Context, folder uint64) (TrashItem, error) {
	var md TrashItem
	_, err := c.do(ctx, "trash_list", false, id(folder), &md)
	return md, err
}

// UserInfo is the part of pCloud's userinfo reply Stratus shows on the
// Account page. Read only.
type UserInfo struct {
	UserID          uint64 `json:"userid"`
	Email           string `json:"email"`
	EmailVerified   bool   `json:"emailverified"`
	Premium         bool   `json:"premium"`
	PremiumLifetime bool   `json:"premiumlifetime"`
	PremiumExpires  string `json:"premiumexpires"`
	Business        bool   `json:"business"`
	Quota           int64  `json:"quota"`
	UsedQuota       int64  `json:"usedquota"`
}

// Account returns the login's account details (userinfo).
func (c *Client) Account(ctx context.Context) (UserInfo, error) {
	body, _, err := c.send(ctx, "userinfo", false, url.Values{})
	if err != nil {
		return UserInfo{}, err
	}
	var u UserInfo
	if err := json.Unmarshal(body, &u); err != nil {
		return UserInfo{}, fmt.Errorf("pcloud userinfo: %w", err)
	}
	return u, nil
}

// UserID returns the account id of the client's login (userinfo).
func (c *Client) UserID(ctx context.Context) (uint64, error) {
	u, err := c.Account(ctx)
	return u.UserID, err
}

// Logout ends a password-login session on pCloud's side.
func (c *Client) Logout(ctx context.Context) error {
	_, _, err := c.send(ctx, "logout", true, url.Values{})
	return err
}

// ErrVerifyCode: pCloud wants a verification code with this password sign-in
// (1022 "Please provide 'code'", seen live 2026-12-14 on a sign-in from a new
// device). Repeat SessionLogin with the code.
var ErrVerifyCode = errors.New("pCloud asks for a verification code for this sign-in")

// ErrTwoFactor: the account needs a two-factor code; pass Token to TFALogin.
type ErrTwoFactor struct{ Token string }

func (e *ErrTwoFactor) Error() string { return "pCloud asks for a two-factor code" }

// Session is the result of a password login.
type Session struct {
	Auth   string
	UserID uint64
}

func login(ctx context.Context, hc *http.Client, base, method string, form url.Values) (Session, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		return Session{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, _, err := doRequest(hc, req, method)
	var ae *APIError
	if errors.As(err, &ae) && ae.Code == 2297 {
		var r struct {
			Token string `json:"token"`
		}
		json.Unmarshal(ae.body, &r)
		if r.Token == "" {
			return Session{}, errors.New("pCloud asked for a two-factor code but sent no login token")
		}
		return Session{}, &ErrTwoFactor{Token: r.Token}
	}
	if errors.As(err, &ae) && ae.Code == 1022 {
		return Session{}, ErrVerifyCode
	}
	if err != nil {
		return Session{}, err
	}
	var r struct {
		Auth   string `json:"auth"`
		UserID uint64 `json:"userid"`
	}
	json.Unmarshal(body, &r)
	if r.Auth == "" {
		return Session{}, fmt.Errorf("pcloud %s: no session in the reply", method)
	}
	return Session{Auth: r.Auth, UserID: r.UserID}, nil
}

// SessionLogin signs in with email and password (POST body only) and returns
// a session token. The password is not kept. pCloud may answer
// ErrVerifyCode (repeat with code) or *ErrTwoFactor (finish with TFALogin).
// Never retried here: failed logins count against pCloud's login limit.
func SessionLogin(ctx context.Context, base, email, password, code string) (Session, error) {
	form := url.Values{"getauth": {"1"}, "logout": {"1"}, "username": {email}, "password": {password}}
	if code != "" {
		form.Set("code", code)
	}
	return login(ctx, &http.Client{Timeout: 60 * time.Second}, base, "userinfo", form)
}

// TFALogin finishes a two-factor sign-in with the code from the owner's app.
func TFALogin(ctx context.Context, base, token, code string) (Session, error) {
	return login(ctx, &http.Client{Timeout: 60 * time.Second}, base, "tfa_login",
		url.Values{"token": {token}, "code": {code}})
}
