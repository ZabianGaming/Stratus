package pcloudapi

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi/pcloudfake"
)

func testClient(url string) *Client {
	c := New(url, "good")
	c.MinInterval = 0
	return c
}

func TestCreateFolderReportsExistsAsTypedError(t *testing.T) {
	_, srv := pcloudfake.New()
	defer srv.Close()
	c := testClient(srv.URL)
	if _, err := c.CreateFolder(context.Background(), 0, "x"); err != nil {
		t.Fatal(err)
	}
	_, err := c.CreateFolder(context.Background(), 0, "x")
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != 2004 || !IsExists(err) {
		t.Fatalf("got %v", err)
	}
}

func TestWritesArePOSTAndTokenIsAHeader(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	c := testClient(srv.URL)
	if _, err := c.CreateFolder(context.Background(), 0, "y"); err != nil {
		t.Fatalf("write rejected (not POST or bad auth): %v", err)
	}
	f.Lock(func() { f.Token = "other" })
	_, err := c.ListFolder(context.Background(), 0)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != 2094 {
		t.Fatalf("auth failure not surfaced as 2094: %v", err)
	}
}

func TestServerTimeComesFromDateHeader(t *testing.T) {
	_, srv := pcloudfake.New()
	defer srv.Close()
	c := testClient(srv.URL)
	m, err := c.ListFolder(context.Background(), 0)
	if err != nil || m.ServerTime.IsZero() {
		t.Fatalf("no server time: %v", err)
	}
}

func TestErrorStringNeverContainsToken(t *testing.T) {
	_, srv := pcloudfake.New()
	defer srv.Close()
	c := New(srv.URL, "SUPER-SECRET")
	c.MinInterval = 0
	_, err := c.ListFolder(context.Background(), 0)
	if err == nil {
		t.Fatal("expected auth error")
	}
	if strings.Contains(err.Error(), "SUPER-SECRET") {
		t.Fatal("token leaked into error text")
	}
}

func TestTrashNeedsAPasswordSession(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	f.Lock(func() {
		f.UserID, f.Email, f.Password = 42, "me@example.com", "pw"
		f.Trash = map[uint64][]map[string]any{0: {
			{"name": "old.txt", "isfolder": false, "fileid": 7, "size": 759, "origparentfolderid": 12,
				"modified": "Mon, 07 Dec 2026 10:00:00 +0000"},
			{"name": "Photos", "isfolder": true, "folderid": 99},
		}}
	})
	ctx := context.Background()
	if _, err := testClient(srv.URL).TrashList(ctx, 0); !IsLoginNeeded(err) {
		t.Fatalf("OAuth token must be refused like the live API: %v", err)
	}
	if _, err := SessionLogin(ctx, srv.URL, "me@example.com", "wrong", ""); !IsLoginNeeded(err) {
		t.Fatalf("wrong password: %v", err)
	}
	s, err := SessionLogin(ctx, srv.URL, "me@example.com", "pw", "")
	if err != nil || s.Auth == "" || s.UserID != 42 {
		t.Fatalf("login: %+v %v", s, err)
	}
	c := NewSession(srv.URL, s.Auth)
	c.MinInterval = 0
	got, err := c.TrashList(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Contents) != 2 || got.Contents[0].Size != 759 || got.Contents[0].OrigParent != 12 ||
		got.Contents[0].ModifiedTime().Day() != 7 || !got.Contents[1].IsFolder || got.Contents[1].FolderID != 99 {
		t.Fatalf("got %+v", got)
	}
	if _, err := c.TrashList(ctx, 5); !IsNotFound(err) {
		t.Fatalf("missing trash folder: %v", err)
	}
	if id, err := c.UserID(ctx); err != nil || id != 42 {
		t.Fatalf("userinfo: %d %v", id, err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TrashList(ctx, 0); err == nil {
		t.Fatal("a signed-out session must stop working")
	}
}

func TestTwoFactorLogin(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	f.Lock(func() { f.UserID, f.Email, f.Password, f.TFACode = 42, "me@example.com", "pw", "123456" })
	ctx := context.Background()
	_, err := SessionLogin(ctx, srv.URL, "me@example.com", "pw", "")
	var tf *ErrTwoFactor
	if !errors.As(err, &tf) || tf.Token == "" {
		t.Fatalf("want a two-factor request, got %v", err)
	}
	if f.Count("userinfo") != 1 {
		t.Fatal("the password must be sent once")
	}
	if _, err := TFALogin(ctx, srv.URL, tf.Token, "000000"); err == nil {
		t.Fatal("wrong code accepted")
	}
	if s, err := TFALogin(ctx, srv.URL, tf.Token, "123456"); err != nil || s.Auth == "" {
		t.Fatalf("tfa: %+v %v", s, err)
	}
}

func TestVerificationCodeLogin(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	f.Lock(func() { f.UserID, f.Email, f.Password, f.VerifyCode = 42, "me@example.com", "pw", "ABC123" })
	ctx := context.Background()
	if _, err := SessionLogin(ctx, srv.URL, "me@example.com", "pw", ""); !errors.Is(err, ErrVerifyCode) {
		t.Fatalf("want a verification-code request (1022), got %v", err)
	}
	if _, err := SessionLogin(ctx, srv.URL, "me@example.com", "pw", "nope"); err == nil {
		t.Fatal("wrong code accepted")
	}
	if s, err := SessionLogin(ctx, srv.URL, "me@example.com", "pw", "ABC123"); err != nil || s.Auth == "" {
		t.Fatalf("login with code: %+v %v", s, err)
	}
}

func TestDiffReturnsEventsAfterPosition(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	c := testClient(srv.URL)
	ctx := context.Background()
	p, err := c.DiffLast(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f.Event("createfile", map[string]any{"parentfolderid": 5, "fileid": 9, "name": "a.txt"})
	next, ev, err := c.Diff(ctx, p)
	if err != nil || len(ev) != 1 || ev[0].Event != "createfile" || ev[0].Meta.ParentFolderID != 5 || ev[0].Meta.FileID != 9 || next <= p {
		t.Fatalf("diff: next=%d %+v %v", next, ev, err)
	}
	if n2, ev, err := c.Diff(ctx, next); !errors.Is(err, ErrNoChange) || len(ev) != 0 || n2 != next {
		t.Fatalf("quiet feed: %d %+v %v", n2, ev, err)
	}
	// A waiting diff returns as soon as something changes.
	go func() { time.Sleep(50 * time.Millisecond); c2 := testClient(srv.URL); c2.CreateFolder(ctx, 0, "new") }()
	f.Lock(func() { f.BlockFor = 5 * time.Second })
	start := time.Now()
	if _, ev, err := c.Diff(ctx, next); err != nil || len(ev) != 1 || ev[0].Event != "createfolder" || !ev[0].Meta.IsFolder || time.Since(start) > 3*time.Second {
		t.Fatalf("blocking diff: %+v %v after %v", ev, err, time.Since(start))
	}
	sub, err := c.Subfolders(ctx, 0)
	if err != nil || len(sub.Contents) != 1 || sub.Contents[0].Parent != 0 || sub.Contents[0].Name != "new" {
		t.Fatalf("subfolders: %+v %v", sub, err)
	}
}
