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
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

type APIError struct {
	Method string
	Code   int
	Msg    string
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

// IsNotFound: 2005 directory / 2009 file does not exist.
func IsNotFound(err error) bool { c := code(err); return c == 2005 || c == 2009 }

type Folder struct {
	ID         uint64    `json:"folderid"`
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
	HTTP        *http.Client
	MinInterval time.Duration
	mu          sync.Mutex
	last        time.Time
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
	if err := c.pace(ctx); err != nil {
		return time.Time{}, err
	}
	verb := http.MethodGet
	if write {
		verb = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, verb, c.base+"/"+method+"?"+params.Encode(), nil)
	if err != nil {
		return time.Time{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drop the URL from the message; it never holds the token, but keep logs lean
		}
		return time.Time{}, fmt.Errorf("pcloud %s: transport: %w", method, err)
	}
	defer resp.Body.Close()
	var body struct {
		Result   int             `json:"result"`
		Error    string          `json:"error"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return time.Time{}, fmt.Errorf("pcloud %s: bad response (HTTP %d): %w", method, resp.StatusCode, err)
	}
	if body.Result != 0 {
		return time.Time{}, &APIError{Method: method, Code: body.Result, Msg: body.Error}
	}
	if len(body.Metadata) > 0 {
		if err := json.Unmarshal(body.Metadata, out); err != nil {
			return time.Time{}, fmt.Errorf("pcloud %s: bad metadata: %w", method, err)
		}
	}
	date, _ := http.ParseTime(resp.Header.Get("Date"))
	return date, nil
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
	Contents   []TrashItem `json:"contents"`
}

// ModifiedTime parses pCloud's RFC 1123 timestamp.
func (t TrashItem) ModifiedTime() time.Time {
	v, _ := time.Parse(time.RFC1123Z, t.Modified)
	return v
}

// TrashList lists one folder of the Trash (0 is its root), one level deep.
// Read only: it never restores or deletes anything.
func (c *Client) TrashList(ctx context.Context, folder uint64) (TrashItem, error) {
	var md TrashItem
	_, err := c.do(ctx, "trash_list", false, id(folder), &md)
	return md, err
}
