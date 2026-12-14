package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

func TestTrashListPagesFiltersAndCaches(t *testing.T) {
	f, srv := pcloudfake.New()
	defer srv.Close()
	var root []map[string]any
	for i := 0; i < 450; i++ {
		root = append(root, map[string]any{"name": fmt.Sprintf("file%03d.txt", i), "fileid": i + 1, "size": 10,
			"modified": "Mon, 07 Dec 2026 10:00:00 +0000"})
	}
	root = append(root, map[string]any{"name": "Old photos", "isfolder": true, "folderid": 77})
	f.Lock(func() {
		f.Trash = map[uint64][]map[string]any{0: root, 77: {{"name": "a.jpg", "fileid": 900, "size": 5}}}
	})
	tv := &trashView{client: func() (*pcloudapi.Client, error) {
		c := pcloudapi.New(srv.URL, "good")
		c.MinInterval = 0
		return c, nil
	}}
	poll := func(req string) (map[string]any, error) {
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
	call := func(req string) map[string]any {
		t.Helper()
		m, err := poll(req)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	first := call(`{}`)
	items := first["items"].([]any)
	if len(items) != trashPageMax || first["matches"].(float64) != 451 || first["files"].(float64) != 450 ||
		first["folders"].(float64) != 1 || first["bytes"].(float64) != 4500 {
		t.Fatalf("first page: %d items, %v", len(items), first)
	}
	if top := items[0].(map[string]any); top["folder"] != true || top["id"].(float64) != 77 {
		t.Fatalf("folders come first: %v", top)
	}
	last := call(`{"offset":400}`)
	if n := len(last["items"].([]any)); n != 51 {
		t.Fatalf("last page has %d items", n)
	}
	if m := call(`{"filter":"FILE04"}`); m["matches"].(float64) != 10 {
		t.Fatalf("filter: %v", m["matches"])
	}
	if n := f.Count("trash_list"); n != 1 {
		t.Fatalf("paging and filtering must reuse one listing; trash_list called %d times", n)
	}
	sub := call(`{"folder":77}`)
	if sub["files"].(float64) != 1 {
		t.Fatalf("subfolder: %v", sub)
	}
	if _, err := poll(`{"folder":5}`); err == nil {
		t.Fatal("a folder that left the trash must report an error")
	}
}
