package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/config/configstruct"
	"github.com/rclone/rclone/fs/config/obscure"
	"github.com/rclone/rclone/fs/fshttp"
	"github.com/rclone/rclone/lib/encoder"
	"github.com/rclone/rclone/lib/oauthutil"
	"github.com/rclone/rclone/lib/rest"
)

var (
	// ErrAuth: pCloud refused the log-in. The feed stops: retrying with a bad
	// token is what gets an IP blocked.
	ErrAuth = errors.New("pcsindex: pCloud refused the log-in")
	// ErrRateLimited: pCloud asked this client to slow down.
	ErrRateLimited = errors.New("pcsindex: pCloud rate limit")
)

// diffWait bounds one long-poll; pCloud answers a blocked diff within about 60 s.
const diffWait = 90 * time.Second

// restAPI is the API over pCloud's JSON API; dl fetches from pCloud's file
// servers (download links need no log-in, so it carries none).
type restAPI struct {
	srv    *rest.Client
	dl     *http.Client
	scheme string
	enc    encoder.MultiEncoder // the wrapped remote's name encoding
}

// refusedError is pCloud refusing this one request (1000–4999, other than the
// log-in and the rate limit): asking again gives the same answer.
type refusedError struct {
	code int
	msg  string
}

func (e *refusedError) Error() string {
	return fmt.Sprintf("pcsindex: pCloud error %d: %s", e.code, e.msg)
}

func newRestAPI(c *http.Client, root string) *restAPI {
	return &restAPI{srv: rest.NewClient(c).SetRoot(root), dl: c, scheme: "https"}
}

// newAPI connects with the wrapped pCloud remote's own log-in (config section
// name, read through m) and returns the API and the remote's root folder ID.
func newAPI(ctx context.Context, name string, m configmap.Mapper) (API, string, error) {
	host, _ := m.Get("hostname")
	if host == "" {
		host = "api.pcloud.com"
	}
	cfg := &oauthutil.Config{
		AuthURL:      "https://my.pcloud.com/oauth2/authorize",
		TokenURL:     "https://" + host + "/oauth2_token",
		ClientID:     "DnONSzyJXpm", // rclone's public pCloud client (backend/pcloud)
		ClientSecret: obscure.MustReveal("ej1OIF39VOQQ0PXaSdK9ztkLw3tdLNscW2157TKNQdQKkICR4uU7aFg4eFM"),
		RedirectURL:  oauthutil.RedirectLocalhostURL,
	}
	client, _, err := oauthutil.NewClient(ctx, name, m, cfg)
	if err != nil {
		return nil, "", fmt.Errorf("pcsindex: log-in of %q: %w", name, err)
	}
	root, _ := m.Get("root_folder_id")
	switch {
	case root == "":
		root = "d0"
	case !strings.HasPrefix(root, "d"):
		root = "d" + root
	}
	a := newRestAPI(client, "https://"+host)
	a.dl = fshttp.NewClient(ctx)
	opt := struct {
		Enc encoder.MultiEncoder `config:"encoding"`
	}{}
	if err := configstruct.Set(m, &opt); err != nil {
		return nil, "", err
	}
	a.enc = opt.Enc
	return a, root, nil
}

type apiResult struct {
	Result int    `json:"result"`
	Error  string `json:"error"`
}

func (r apiResult) err() error {
	switch r.Result {
	case 0:
		return nil
	case 1000, 2000, 2094:
		return fmt.Errorf("%w (%d %s)", ErrAuth, r.Result, r.Error)
	case 4000:
		return fmt.Errorf("%w (%d %s)", ErrRateLimited, r.Result, r.Error)
	}
	if r.Result < 5000 {
		return &refusedError{r.Result, r.Error}
	}
	return fmt.Errorf("pcsindex: pCloud error %d: %s", r.Result, r.Error)
}

func (a *restAPI) call(ctx context.Context, p string, q url.Values, out any) error {
	_, err := a.srv.CallJSON(ctx, &rest.Opts{Method: "GET", Path: p, Parameters: q}, nil, out)
	return err
}

func (a *restAPI) Account(ctx context.Context) (string, error) {
	var r struct {
		apiResult
		UserID int64 `json:"userid"`
	}
	if err := a.call(ctx, "/userinfo", nil, &r); err != nil {
		return "", err
	}
	if err := r.err(); err != nil {
		return "", err
	}
	return strconv.FormatInt(r.UserID, 10), nil
}

type diffResult struct {
	apiResult
	DiffID  int64 `json:"diffid"`
	Entries []struct {
		Event    string `json:"event"`
		Metadata *struct {
			IsFolder bool  `json:"isfolder"`
			FileID   int64 `json:"fileid"`
			FolderID int64 `json:"folderid"`
			Parent   int64 `json:"parentfolderid"`
		} `json:"metadata"`
	} `json:"entries"`
}

func (a *restAPI) DiffLast(ctx context.Context) (int64, error) {
	var r diffResult
	if err := a.call(ctx, "/diff", url.Values{"last": {"0"}}, &r); err != nil {
		return 0, err
	}
	if err := r.err(); err != nil {
		return 0, err
	}
	return r.DiffID, nil
}

// Diff long-polls the feed after from. A poll that times out is "no change". An
// API error other than log-in or rate limit means the position is no longer
// usable: reset.
func (a *restAPI) Diff(ctx context.Context, from int64) (int64, []Event, bool, error) {
	pctx, cancel := context.WithTimeout(ctx, diffWait)
	defer cancel()
	var r diffResult
	q := url.Values{"diffid": {strconv.FormatInt(from, 10)}, "block": {"1"}}
	if err := a.call(pctx, "/diff", q, &r); err != nil {
		if ctx.Err() == nil && errors.Is(pctx.Err(), context.DeadlineExceeded) {
			return from, nil, false, nil
		}
		return from, nil, false, err
	}
	if err := r.err(); err != nil {
		if errors.Is(err, ErrAuth) || errors.Is(err, ErrRateLimited) || r.Result >= 5000 {
			return from, nil, false, err // a server fault is transient: back off
		}
		return from, nil, true, nil
	}
	var ev []Event
	for _, e := range r.Entries {
		m := e.Metadata
		if m == nil {
			continue
		}
		id := "f" + strconv.FormatInt(m.FileID, 10)
		if m.IsFolder {
			id = "d" + strconv.FormatInt(m.FolderID, 10)
		}
		ev = append(ev, Event{Kind: e.Event, ID: id, Parent: "d" + strconv.FormatInt(m.Parent, 10)})
	}
	next := r.DiffID
	if next == 0 {
		next = from
	}
	return next, ev, false, nil
}

// ReadRanges downloads byte ranges ([start, length]) of the file with the given
// pCloud ID: one download link, then one ranged request per range. A range past
// the end comes back short. Used by the drive's header store (fork P-15).
func (a *restAPI) ReadRanges(ctx context.Context, id string, rs [][2]int64) ([][]byte, error) {
	if len(id) < 2 || id[0] != 'f' {
		return nil, fmt.Errorf("pcsindex: %q is not a file ID", id)
	}
	var link struct {
		apiResult
		Path  string   `json:"path"`
		Hosts []string `json:"hosts"`
	}
	if err := a.call(ctx, "/getfilelink", url.Values{"fileid": {id[1:]}}, &link); err != nil {
		return nil, err
	}
	if err := link.err(); err != nil {
		return nil, err
	}
	if len(link.Hosts) == 0 {
		return nil, errors.New("pcsindex: download link without a host")
	}
	u := a.scheme + "://" + link.Hosts[0] + link.Path
	out := make([][]byte, len(rs))
	errs := make([]error, len(rs))
	var wg sync.WaitGroup
	for i, r := range rs { // the ranges at once: each is a round trip to pCloud
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], errs[i] = a.getRange(ctx, u, r)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func (a *restAPI) getRange(ctx context.Context, u string, r [2]int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", r[0], r[0]+r[1]-1))
	resp, err := a.dl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return readRange(resp, r)
}

func readRange(resp *http.Response, r [2]int64) ([]byte, error) {
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK: // the whole file: skip to the start
		if _, err := io.CopyN(io.Discard, resp.Body, r[0]); err != nil {
			return nil, err
		}
	case http.StatusRequestedRangeNotSatisfiable:
		return nil, nil
	default:
		return nil, fmt.Errorf("pcsindex: download: %s", resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, r[1]))
	return b, err
}
