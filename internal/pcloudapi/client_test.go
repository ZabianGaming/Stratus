package pcloudapi

import (
	"context"
	"errors"
	"strings"
	"testing"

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

func TestTrashListIsAReadOnlyGET(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	f.Lock(func() {
		f.Trash = map[uint64][]map[string]any{0: {
			{"name": "old.txt", "isfolder": false, "fileid": 7, "size": 759, "origparentfolderid": 12,
				"modified": "Mon, 07 Dec 2026 10:00:00 +0000"},
			{"name": "Photos", "isfolder": true, "folderid": 99},
		}}
	})
	c := testClient(srv.URL)
	got, err := c.TrashList(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Contents) != 2 || got.Contents[0].Size != 759 || got.Contents[0].OrigParent != 12 ||
		got.Contents[0].ModifiedTime().Day() != 7 || !got.Contents[1].IsFolder || got.Contents[1].FolderID != 99 {
		t.Fatalf("got %+v", got)
	}
	if _, err := c.TrashList(context.Background(), 5); !IsNotFound(err) {
		t.Fatalf("missing trash folder: %v", err)
	}
}
