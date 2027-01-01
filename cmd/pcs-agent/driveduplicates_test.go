package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"pcloudsync/internal/mount"
)

func TestDriveDuplicatesStates(t *testing.T) {
	answer := func(d mount.Duplicates, err error) duplicatesFunc {
		return func(context.Context, mount.DupQuery) (mount.Duplicates, error) { return d, err }
	}
	ready := answer(mount.Duplicates{State: "ready", Total: 1, ExtraSize: 7, Scan: mount.DupScan{Running: true, Total: 9},
		Groups: []mount.DupGroup{{Size: 7, Extra: 7, Files: []mount.DupFile{{ID: "f1", Remote: "a:b/c?.jpg"}, {ID: "f2", Remote: "d"}}}}}, nil)
	on := func(state string) *mountStatus {
		return &mountStatus{Name: netDriveName, Letter: "P", State: state}
	}
	for _, c := range []struct {
		st   *mountStatus
		ask  duplicatesFunc
		want string
	}{
		{nil, nil, "off"},
		{on("starting"), ready, "starting"},
		{on("held"), nil, "unavailable"},
		{on("running"), answer(mount.Duplicates{State: "building"}, nil), "building"},
		{on("running"), answer(mount.Duplicates{}, mount.ErrNoSearch), "none"},
		{on("running"), ready, "ready"},
	} {
		out, err := driveDuplicates(context.Background(), json.RawMessage(`{}`), c.st, c.ask)
		if err != nil {
			t.Fatal(c.want, err)
		}
		r := out.(duplicatesReply)
		if r.State != c.want || r.Groups == nil || (len(r.Groups) == 1) != (c.want == "ready") {
			t.Errorf("%+v: %+v, want %s", c.st, r, c.want)
		}
		if c.want == "ready" && (r.Groups[0].Files[0].Path != "P:\\a\uf03ab\\c\uf03f.jpg" || !r.Scan.Running || r.ExtraSize != 7 || r.Next != 0) {
			t.Errorf("answer %+v", r)
		}
	}
	if _, err := driveDuplicates(context.Background(), json.RawMessage(`{}`), on("running"), answer(mount.Duplicates{}, errors.New("rc: Secret failed"))); err == nil || strings.Contains(err.Error(), "Secret") {
		t.Errorf("failing drive: %v", err)
	}
}

func TestDriveDuplicatesChecksInput(t *testing.T) {
	var got []mount.DupQuery
	ask := func(_ context.Context, q mount.DupQuery) (mount.Duplicates, error) {
		got = append(got, q)
		return mount.Duplicates{State: "ready"}, nil
	}
	st := &mountStatus{State: "running", Letter: "P"}
	for _, raw := range []string{``, `{"offset":-1}`, `{"scan":"delete"}`, `{"scan":1}`, `{"path":"x"}`} {
		if _, err := driveDuplicates(context.Background(), json.RawMessage(raw), st, ask); err == nil || len(got) != 0 {
			t.Errorf("accepted %q", raw)
		}
	}
	for _, scan := range []string{"start", "stop"} {
		if _, err := driveDuplicates(context.Background(), json.RawMessage(`{"offset":50,"scan":"`+scan+`"}`), st, ask); err != nil || got[len(got)-1] != (mount.DupQuery{Offset: 50, Scan: scan}) {
			t.Errorf("%s: asked %+v, %v", scan, got, err)
		}
	}
}

// Long paths must fit the agent's pipe (256 KB); paging from next reaches every
// group, and copies left out of a large group are counted.
func TestDriveDuplicatesReplyFitsPipe(t *testing.T) {
	const groups, files = 60, 100
	long := strings.Repeat("写真&フォルダ/", 100)
	ask := func(_ context.Context, q mount.DupQuery) (mount.Duplicates, error) {
		d := mount.Duplicates{State: "ready", Total: groups}
		for g := q.Offset; g < min(groups, q.Offset+50); g++ {
			grp := mount.DupGroup{Size: int64(g), MoreFiles: 5}
			for i := range files {
				grp.Files = append(grp.Files, mount.DupFile{Remote: fmt.Sprint(long, g, "-", i)})
			}
			d.Groups = append(d.Groups, grp)
		}
		return d, nil
	}
	seen, offset := 0, 0
	for range groups + 1 {
		out, err := driveDuplicates(context.Background(), json.RawMessage(fmt.Sprintf(`{"offset":%d}`, offset)), &mountStatus{State: "running", Letter: "P"}, ask)
		if err != nil {
			t.Fatal(err)
		}
		r := out.(duplicatesReply)
		if b, _ := json.Marshal(r); len(b) > 210<<10 || len(r.Groups) == 0 {
			t.Fatalf("%d bytes, %d groups", len(b), len(r.Groups))
		}
		for _, g := range r.Groups {
			if g.Size != int64(seen) || len(g.Files) < 2 || len(g.Files)+g.MoreFiles != files+5 {
				t.Fatalf("group %d: size %d, %d files and %d more", seen, g.Size, len(g.Files), g.MoreFiles)
			}
			seen++
		}
		if offset = r.Next; offset == 0 {
			break
		}
	}
	if seen != groups {
		t.Fatalf("paging reached %d of %d groups", seen, groups)
	}
}
