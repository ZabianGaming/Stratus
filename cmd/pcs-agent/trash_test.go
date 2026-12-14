package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

type memSession struct{ s *trashSession }

func (m *memSession) load() (trashSession, error) {
	if m.s == nil {
		return trashSession{}, errTrashLogin
	}
	return *m.s, nil
}
func (m *memSession) save(s trashSession) error { m.s = &s; return nil }
func (m *memSession) remove()                   { m.s = nil }

func newTestTrash(t *testing.T) (*pcloudfake.Cloud, *trashView, *memSession, []string) {
	f, srv := pcloudfake.New()
	t.Cleanup(srv.Close)
	var root []map[string]any
	for i := 0; i < 450; i++ {
		root = append(root, map[string]any{"name": fmt.Sprintf("file%03d.txt", i), "fileid": i + 1, "size": 10,
			"modified": "Mon, 07 Dec 2026 10:00:00 +0000"})
	}
	root = append(root, map[string]any{"name": "Old photos", "isfolder": true, "folderid": 77})
	f.Lock(func() {
		f.UserID, f.Email, f.Password = 42, "me@example.com", "pw"
		// The Trash root is too big for pCloud to list (live finding), so
		// deleted items are found where they were: in live folders.
		f.Trash = map[uint64][]map[string]any{77: {{"name": "a.jpg", "fileid": 900, "size": 5}}}
		f.Deleted = map[uint64][]map[string]any{0: root}
	})
	setup := pcloudapi.New(srv.URL, "good")
	setup.MinInterval = 0
	if _, err := setup.CreateFolder(context.Background(), 0, "Documents"); err != nil {
		t.Fatal(err)
	}
	mem := &memSession{}
	var events []string
	tv := &trashView{store: mem, rec: func(k, d string) { events = append(events, k+": "+d) },
		account: func() (string, *pcloudapi.Client, error) {
			c := pcloudapi.New(srv.URL, "good")
			c.MinInterval = 0
			return srv.URL, c, nil
		}}
	return f, tv, mem, events
}

func pollTrash(t *testing.T, tv *trashView, req string) (map[string]any, error) {
	t.Helper()
	for i := 0; i < 200; i++ {
		out, err := tv.list(context.Background(), json.RawMessage(req))
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		json.Unmarshal(b, &m)
		if m["loading"] != true {
			return m, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("trash listing never finished")
	return nil, nil
}

func TestTrashListPagesFiltersAndCaches(t *testing.T) {
	f, tv, _, _ := newTestTrash(t)
	if m, _ := pollTrash(t, tv, `{}`); m["needs_login"] != true {
		t.Fatalf("without a session the dashboard must be asked to sign in: %v", m)
	}
	if _, err := tv.login(context.Background(), json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err != nil {
		t.Fatal(err)
	}
	call := func(req string) map[string]any {
		t.Helper()
		m, err := pollTrash(t, tv, req)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := call(`{}`)
	items := first["items"].([]any)
	if len(items) != trashPageMax || first["matches"].(float64) != 452 || first["files"].(float64) != 450 ||
		first["folders"].(float64) != 1 || first["live"].(float64) != 1 || first["bytes"].(float64) != 4500 {
		t.Fatalf("first page: %d items, %v", len(items), first)
	}
	if top := items[0].(map[string]any); top["folder"] != true || top["deleted"] != true || top["id"].(float64) != 77 {
		t.Fatalf("deleted folders come first: %v", top)
	}
	lastPage := call(`{"offset":400}`)["items"].([]any)
	if n := len(lastPage); n != 52 {
		t.Fatalf("last page has %d items", n)
	}
	if live := lastPage[51].(map[string]any); live["name"] != "Documents" || live["deleted"] != false || live["folder"] != true {
		t.Fatalf("live folders come last, to look further: %v", live)
	}
	if m := call(`{"filter":"FILE04"}`); m["matches"].(float64) != 10 {
		t.Fatalf("filter: %v", m["matches"])
	}
	if n := f.Count("listfolder"); n != 1 {
		t.Fatalf("paging and filtering must reuse one listing; listfolder called %d times", n)
	}
	if f.Count("trash_list") != 0 {
		t.Fatal("the Trash root must not be listed (too big for pCloud)")
	}
	if sub := call(`{"folder":77,"trash":true}`); sub["files"].(float64) != 1 {
		t.Fatalf("deleted folder: %v", sub)
	}
	if _, err := pollTrash(t, tv, `{"folder":5}`); err == nil {
		t.Fatal("a folder that left the trash must report an error")
	}
}

func TestTrashLoginChecksAccountAndSignsOut(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"bad"}`)); err == nil ||
		!strings.Contains(err.Error(), "wrong email or password") {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err == nil ||
		!strings.Contains(err.Error(), "wait") {
		t.Fatalf("logins must be spaced out: %v", err)
	}
	tv.lastTry = time.Time{}
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err != nil {
		t.Fatal(err)
	}
	if mem.s == nil || mem.s.UserID != 42 || mem.s.Auth == "" {
		t.Fatalf("session not stored: %+v", mem.s)
	}
	// Expired elsewhere: the next listing asks to sign in again and forgets it.
	f.Lock(func() { f.Sessions = map[string]bool{} })
	if m, err := pollTrash(t, tv, `{}`); err != nil || m["needs_login"] != true || m["expired"] != true {
		t.Fatalf("expired session: %v %v", m, err)
	}
	if mem.s != nil {
		t.Fatal("an expired session must be deleted")
	}
	tv.lastTry = time.Time{}
	tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`))
	if _, err := tv.logout(ctx); err != nil || mem.s != nil {
		t.Fatalf("logout: %v %+v", err, mem.s)
	}
	live := -1
	f.Lock(func() { live = len(f.Sessions) })
	if live != 0 {
		t.Fatal("logout must revoke the session on pCloud")
	}
}

func TestTrashLoginRefusesAnotherAccount(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	orig := tv.account
	f.Lock(func() { f.UserID = 99 }) // the password belongs to account 99
	// A second fake is the synced account (42).
	f2, srv2 := pcloudfake.New()
	defer srv2.Close()
	f2.Lock(func() { f2.UserID = 42 })
	tv.account = func() (string, *pcloudapi.Client, error) {
		b, _, _ := orig()
		c := pcloudapi.New(srv2.URL, "good")
		c.MinInterval = 0
		return b, c, nil
	}
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err == nil ||
		!strings.Contains(err.Error(), "different pCloud account") {
		t.Fatalf("another account: %v", err)
	}
	n := -1
	f.Lock(func() { n = len(f.Sessions) })
	if mem.s != nil || n != 0 {
		t.Fatalf("the other account's session must be revoked and not stored (stored=%v live=%d)", mem.s != nil, n)
	}
}

func TestTrashTwoFactorLogin(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	f.Lock(func() { f.TFACode = "123456" })
	out, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`))
	if err != nil || out.(map[string]any)["tfa"] != true {
		t.Fatalf("want a code request: %v %v", out, err)
	}
	tv.lastTry = time.Time{}
	if _, err := tv.login(ctx, json.RawMessage(`{"code":"123456"}`)); err != nil {
		t.Fatal(err)
	}
	if mem.s == nil || f.Count("userinfo") != 2 { // one password login, one account check
		t.Fatalf("stored=%v userinfo calls=%d", mem.s != nil, f.Count("userinfo"))
	}
}

func TestTrashVerificationCodeLogin(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	f.Lock(func() { f.VerifyCode = "ABC123" })
	out, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`))
	if err != nil || out.(map[string]any)["verify"] != true {
		t.Fatalf("want a verification-code request: %v %v", out, err)
	}
	tv.lastTry = time.Time{}
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw","verify":"ABC123"}`)); err != nil {
		t.Fatal(err)
	}
	if mem.s == nil {
		t.Fatal("session not stored")
	}
}

func TestTrashWebLogin(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	// Malformed values never reach pCloud.
	if _, err := tv.webLogin(ctx, json.RawMessage(`{"auth":"x y"}`)); err == nil || f.Count("userinfo") != 0 {
		t.Fatalf("malformed: %v (userinfo calls %d)", err, f.Count("userinfo"))
	}
	// A well-formed value pCloud does not know is refused and not stored.
	if _, err := tv.webLogin(ctx, json.RawMessage(`{"auth":"AAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`)); err == nil || mem.s != nil {
		t.Fatalf("unknown session: %v stored=%v", err, mem.s != nil)
	}
	tv.lastTry = time.Time{}
	// A website session of the synced account is kept.
	f.Lock(func() { f.Sessions = map[string]bool{"WebSession0123456789abcdef": true} })
	if _, err := tv.webLogin(ctx, json.RawMessage(`{"auth":"WebSession0123456789abcdef"}`)); err != nil {
		t.Fatal(err)
	}
	if mem.s == nil || mem.s.Auth != "WebSession0123456789abcdef" || mem.s.UserID != 42 {
		t.Fatalf("stored %+v", mem.s)
	}
	if m, err := pollTrash(t, tv, `{}`); err != nil || m["files"].(float64) != 450 {
		t.Fatalf("listing with the website session: %v %v", m, err)
	}
}

func TestTrashWebLoginRefusesAnotherAccount(t *testing.T) {
	ctx := context.Background()
	f, tv, mem, _ := newTestTrash(t)
	f.Lock(func() { f.UserID = 99; f.Sessions = map[string]bool{"OtherAccount0123456789ab": true} })
	f2, srv2 := pcloudfake.New()
	defer srv2.Close()
	f2.Lock(func() { f2.UserID = 42 })
	orig := tv.account
	tv.account = func() (string, *pcloudapi.Client, error) {
		b, _, _ := orig()
		c := pcloudapi.New(srv2.URL, "good")
		c.MinInterval = 0
		return b, c, nil
	}
	if _, err := tv.webLogin(ctx, json.RawMessage(`{"auth":"OtherAccount0123456789ab"}`)); err == nil ||
		!strings.Contains(err.Error(), "different pCloud account") || mem.s != nil {
		t.Fatalf("another account: %v stored=%v", err, mem.s != nil)
	}
	live := false
	f.Lock(func() { live = f.Sessions["OtherAccount0123456789ab"] })
	if !live {
		t.Fatal("the other account's website session must not be ended by Stratus")
	}
}

func waitClear(t *testing.T, tv *trashView) clearJob {
	t.Helper()
	for i := 0; i < 200; i++ {
		st, _ := tv.clearStatus()
		if j, ok := st.(clearJob); ok && !j.Running {
			return j
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("permanent delete never finished")
	return clearJob{}
}

func TestTrashClearOnlyDeletesListedTrashItems(t *testing.T) {
	ctx := context.Background()
	f, tv, _, _ := newTestTrash(t)
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err != nil {
		t.Fatal(err)
	}
	clear := func(req string) error { _, err := tv.clear(ctx, json.RawMessage(req)); return err }
	if err := clear(`{"folder":0,"confirm":true,"items":[{"id":1}]}`); err == nil || !strings.Contains(err.Error(), "out of date") {
		t.Fatalf("without a listing: %v", err)
	}
	root, err := pollTrash(t, tv, `{}`)
	if err != nil {
		t.Fatal(err)
	}
	var live uint64
	for _, it := range root["items"].([]any) {
		if m := it.(map[string]any); m["deleted"] == false {
			live = uint64(m["id"].(float64))
		}
	}
	if live == 0 {
		lastPage, _ := pollTrash(t, tv, `{"offset":400}`)
		for _, it := range lastPage["items"].([]any) {
			if m := it.(map[string]any); m["deleted"] == false {
				live = uint64(m["id"].(float64))
			}
		}
	}
	for _, bad := range []string{
		`{"folder":0,"items":[{"id":1}]}`,                                                  // not confirmed
		`{"folder":0,"confirm":true,"items":[{"id":0,"folder":true}]}`,                     // would empty the trash
		fmt.Sprintf(`{"folder":0,"confirm":true,"items":[{"id":%d,"folder":true}]}`, live), // a live folder
		`{"folder":0,"confirm":true,"items":[{"id":1,"folder":true}]}`,                     // wrong kind: file 1 is not a folder
		`{"folder":0,"confirm":true,"items":[{"id":5},{"id":99999}]}`,                      // one unknown item refuses all
		`{"folder":5,"confirm":true,"items":[{"id":1}]}`,                                   // a folder not shown
	} {
		if err := clear(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	if len(f.Cleared) != 0 {
		t.Fatalf("refused requests must not reach pCloud: %v", f.Cleared)
	}
	if err := clear(`{"folder":0,"confirm":true,"items":[{"id":1},{"id":77,"folder":true},{"id":1}]}`); err != nil {
		t.Fatal(err)
	}
	j := waitClear(t, tv)
	if j.Total != 2 || j.Done != 2 || len(j.Failed) != 0 || len(f.Cleared) != 2 {
		t.Fatalf("job %+v cleared %v", j, f.Cleared)
	}
	after, err := pollTrash(t, tv, `{}`)
	if err != nil || after["files"].(float64) != 449 || after["folders"].(float64) != 0 {
		t.Fatalf("after: %v %v", after, err)
	}
	// Gone from pCloud's trash meanwhile (e.g. restored on the website):
	// pCloud refuses, and the job reports it.
	f.Lock(func() { f.Deleted[0] = f.Deleted[0][1:] }) // drops fileid 2
	if err := clear(`{"folder":0,"confirm":true,"items":[{"id":2}]}`); err != nil {
		t.Fatal(err)
	}
	if j := waitClear(t, tv); len(j.Failed) != 1 || j.Failed[0].Error != "no longer in the trash" {
		t.Fatalf("job %+v", j)
	}
}

func TestTrashClearQueuesItemsAddedWhileRunning(t *testing.T) {
	ctx := context.Background()
	f, tv, _, _ := newTestTrash(t)
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release) // never leave a request held if the test fails
	f.ClearGate = gate
	if _, err := tv.login(ctx, json.RawMessage(`{"email":"me@example.com","password":"pw"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := pollTrash(t, tv, `{}`); err != nil {
		t.Fatal(err)
	}
	clear := func(req string) (clearJob, error) {
		st, err := tv.clear(ctx, json.RawMessage(req))
		j, _ := st.(clearJob)
		return j, err
	}
	if _, err := clear(`{"folder":0,"confirm":true,"items":[{"id":1}]}`); err != nil {
		t.Fatal(err)
	}
	// While file 1 is being deleted: add from this folder, and from a deleted
	// folder opened in the trash. Items already waiting are not added twice.
	j, err := clear(`{"folder":0,"confirm":true,"items":[{"id":2},{"id":1}]}`)
	if err != nil || j.Total != 2 || len(j.Queued) != 2 {
		t.Fatalf("queued %+v %v", j, err)
	}
	if _, err := pollTrash(t, tv, `{"folder":77,"trash":true}`); err != nil {
		t.Fatal(err)
	}
	if _, err := clear(`{"folder":77,"trash":true,"confirm":true,"items":[{"id":901}]}`); err == nil {
		t.Fatal("an item not listed was queued")
	}
	if _, err := clear(`{"folder":77,"trash":true,"confirm":true,"items":[{"id":900},{"id":2}]}`); err == nil {
		t.Fatal("an item from another folder's listing was queued")
	}
	if j, err = clear(`{"folder":77,"trash":true,"confirm":true,"items":[{"id":900}]}`); err != nil {
		t.Fatal(err)
	}
	if j.Total != 3 || !reflect.DeepEqual(j.Queued, []string{"f1", "f2", "f900"}) {
		t.Fatalf("queue %+v", j)
	}
	// Cancel drops what waits; the item in progress finishes.
	if _, err := clear(`{"folder":0,"confirm":true,"items":[{"id":3},{"id":4}]}`); err != nil {
		t.Fatal(err)
	}
	gate <- struct{}{} // file 1 done
	for i := 0; i < 200; i++ {
		st, _ := tv.clearStatus()
		if st.(clearJob).Done >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	gate <- struct{}{} // file 2 done
	gate <- struct{}{} // file 900 done
	st, _ := tv.cancelClear()
	c := st.(clearJob)
	if c.Total < 3 {
		t.Fatalf("after cancel %+v", c)
	}
	release()
	j = waitClear(t, tv)
	if len(j.Failed) != 0 || j.Done != j.Total {
		t.Fatalf("job %+v", j)
	}
	got := map[uint64]bool{}
	f.Lock(func() {
		for _, c := range f.Cleared {
			got[c[0]] = true
		}
	})
	if !got[1] || !got[2] || !got[900] {
		t.Fatalf("cleared %v", got)
	}
	// Deleted items disappear from the cached listings at once.
	root, _ := pollTrash(t, tv, `{}`)
	for _, it := range root["items"].([]any) {
		if id := it.(map[string]any)["id"].(float64); id == 1 || id == 2 {
			t.Fatalf("file %v still listed", id)
		}
	}
	if !reflect.DeepEqual(j.Cleared[:3], []string{"f1", "f2", "f900"}) {
		t.Fatalf("cleared keys %v", j.Cleared)
	}
}
