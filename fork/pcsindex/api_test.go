package pcsindex

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"testing"

	"golang.org/x/oauth2"
)

func TestAPIDiffRequests(t *testing.T) {
	var mu sync.Mutex
	var seen []url.Values
	var auth []string
	result := `{"result":0,"diffid":42,"entries":[
	  {"event":"modifyfile","diffid":41,"metadata":{"isfolder":false,"fileid":10,"parentfolderid":3,"name":"c.jpg"}},
	  {"event":"createfolder","diffid":42,"metadata":{"isfolder":true,"folderid":9,"parentfolderid":1,"name":"n"}},
	  {"event":"modifyuserinfo","diffid":42}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Query())
		auth = append(auth, r.Header.Get("Authorization"))
		mu.Unlock()
		switch {
		case r.URL.Path == "/userinfo":
			w.Write([]byte(`{"result":0,"userid":1234}`))
		case r.URL.Query().Get("last") == "0":
			w.Write([]byte(`{"result":0,"diffid":40,"entries":[]}`))
		case r.URL.Query().Get("diffid") == "40":
			w.Write([]byte(result))
		case r.URL.Query().Get("diffid") == "1":
			w.Write([]byte(`{"result":2000,"error":"Log in failed."}`))
		case r.URL.Query().Get("diffid") == "2":
			w.Write([]byte(`{"result":4000,"error":"Too many login tries from this IP address."}`))
		default:
			w.Write([]byte(`{"result":2005,"error":"Directory does not exist."}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	a := newRestAPI(oauth2.NewClient(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"})), srv.URL)

	if acc, err := a.Account(ctx); err != nil || acc != "1234" {
		t.Fatalf("account %q %v", acc, err)
	}
	if last, err := a.DiffLast(ctx); err != nil || last != 40 {
		t.Fatalf("last %d %v", last, err)
	}
	next, ev, reset, err := a.Diff(ctx, 40)
	if err != nil || reset || next != 42 {
		t.Fatalf("diff: next %d reset %v err %v", next, reset, err)
	}
	if !slices.Equal(ev, []Event{{Kind: "modifyfile", ID: "f10", Parent: "d3"}, {Kind: "createfolder", ID: "d9", Parent: "d1"}}) {
		t.Fatalf("events %+v", ev)
	}
	if q := seen[len(seen)-1]; q.Get("block") != "1" || q.Get("diffid") != "40" {
		t.Fatalf("diff query %v", q)
	}
	if _, _, _, err := a.Diff(ctx, 1); !errors.Is(err, ErrAuth) {
		t.Fatalf("log-in failure: %v, want ErrAuth (never retried with a bad token)", err)
	}
	if _, _, _, err := a.Diff(ctx, 2); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("too many tries: %v, want ErrRateLimited", err)
	}
	if _, _, reset, err := a.Diff(ctx, 3); err != nil || !reset {
		t.Fatalf("other API error: reset %v err %v, want a reset", reset, err)
	}
	for _, h := range auth {
		if h != "Bearer tok" {
			t.Fatalf("authorization header %q", h)
		}
	}
}

// After a log-in failure the feed stops: no more requests with a bad token.
func TestFollowStopsOnAuthError(t *testing.T) {
	st, src, api := built(t)
	api.diffs = []fakeDiff{{err: ErrAuth}, {next: 9}}
	follow(t, st, src, api, func() bool { return len(api.Froms()) >= 2 })
	if n := len(api.Froms()); n != 1 {
		t.Fatalf("feed asked %d times after a log-in failure", n)
	}
}
