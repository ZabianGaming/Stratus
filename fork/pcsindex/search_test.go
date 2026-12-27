package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func searchStore(t testing.TB, items []Item) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "s.db"), "1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.ReplaceAll("d0", items, 1); err != nil {
		t.Fatal(err)
	}
	return st
}

func day(n int) time.Time { return t0.AddDate(0, 0, n) }

func library() []Item {
	return []Item{
		{ID: "d1", Parent: "d0", Folder: true, Name: "Beach Trips", Modified: day(0)},
		{ID: "d2", Parent: "d1", Folder: true, Name: "2015", Modified: day(0)},
		{ID: "f1", Parent: "d2", Name: "Beach-Sunset 01.JPG", Size: 3000, Modified: day(1)},
		{ID: "f2", Parent: "d2", Name: "beach.mp4", Size: 900000, Modified: day(3)},
		{ID: "f3", Parent: "d0", Name: "beach notes.pdf", Size: 50, Modified: day(2)},
		{ID: "f4", Parent: "d0", Name: "Cafe\u0301 menu.txt", Size: 10, Modified: day(4)}, // e + accent, as a Mac stores it
		{ID: "f5", Parent: "d0", Name: "backup.zip", Size: 10, Modified: day(5)},
		{ID: "f6", Parent: "d0", Name: "noextension", Size: 10, Modified: day(6)},
	}
}

func TestSearchMatchesAndFilters(t *testing.T) {
	st := searchStore(t, library())
	const sunset, video, notes = "Beach Trips/2015/Beach-Sunset 01.JPG", "Beach Trips/2015/beach.mp4", "beach notes.pdf"
	for name, c := range map[string]struct {
		q    Query
		want []string
	}{
		"newest first":      {Query{Text: "BEACH"}, []string{video, notes, sunset, "Beach Trips"}},
		"every word":        {Query{Text: " 01  beach "}, []string{sunset}},
		"accent":            {Query{Text: "caf\u00e9"}, []string{"Cafe\u0301 menu.txt"}},
		"photo":             {Query{Text: "beach", Kind: "photo"}, []string{sunset}},
		"video":             {Query{Text: "beach", Kind: "video"}, []string{video}},
		"document":          {Query{Text: "beach", Kind: "document"}, []string{notes}},
		"folder":            {Query{Text: "beach", Kind: "folder"}, []string{"Beach Trips"}},
		"archive":           {Query{Text: "backup", Kind: "archive"}, []string{"backup.zip"}},
		"other":             {Query{Text: "no", Kind: "other"}, []string{"noextension"}},
		"min size":          {Query{Text: "beach", MinSize: 3000}, []string{video, sunset}},
		"max size excluded": {Query{Text: "beach", MaxSize: 3000}, []string{notes}},
		"after included":    {Query{Text: "beach", After: day(2)}, []string{video, notes}},
		"before excluded":   {Query{Text: "beach", Before: day(1)}, []string{"Beach Trips"}},
		"none":              {Query{Text: "zebra"}, nil},
	} {
		r, err := st.Search(context.Background(), c.q)
		if err != nil {
			t.Fatal(name, err)
		}
		var got []string
		for _, h := range r.Items {
			got = append(got, h.Remote)
		}
		if !slices.Equal(got, c.want) || r.Total != len(c.want) || r.More || r.Items == nil || r.State != SearchReady {
			t.Errorf("%s: got %q (total %d, more %v), want %q", name, got, r.Total, r.More, c.want)
		}
	}
	if _, err := st.Search(context.Background(), Query{Text: "beach", Kind: "nope"}); err == nil {
		t.Error("unknown kind accepted")
	}
}

func TestSearchFollowsMovesAndDeletes(t *testing.T) {
	st := searchStore(t, library())
	if err := st.Put(Item{ID: "d2", Parent: "d0", Folder: true, Name: "Old", Modified: t0}); err != nil {
		t.Fatal(err)
	}
	r, err := st.Search(context.Background(), Query{Text: "sunset"})
	if err != nil || len(r.Items) != 1 || r.Items[0].Remote != "Old/Beach-Sunset 01.JPG" {
		t.Fatalf("after a move: %+v %v", r, err)
	}
	if err := st.Remove("d2"); err != nil {
		t.Fatal(err)
	}
	if r, _ := st.Search(context.Background(), Query{Text: "sunset"}); len(r.Items) != 0 {
		t.Fatalf("after a delete: %+v", r)
	}
}

func many(n int) []Item {
	items := make([]Item, 0, n+n/100+1)
	for i := 0; i < n; i++ {
		if i%100 == 0 {
			items = append(items, Item{ID: fmt.Sprint("d", 1+i/100), Parent: "d0", Folder: true, Name: fmt.Sprint("Album ", i/100), Modified: t0})
		}
		items = append(items, Item{ID: fmt.Sprint("f", i), Parent: fmt.Sprint("d", 1+i/100), Name: fmt.Sprintf("IMG_%06d.jpg", i),
			Size: 3 << 20, Modified: t0.Add(time.Duration(i) * time.Second)})
	}
	return items
}

func TestSearchCapsAndCancels(t *testing.T) {
	st := searchStore(t, many(3000))
	for _, limit := range []int{0, 5000} {
		r, err := st.Search(context.Background(), Query{Text: "img", Limit: limit})
		if err != nil || len(r.Items) != 200 || r.Total != 3000 || !r.More || r.Items[0].Remote != "Album 29/IMG_002999.jpg" {
			t.Fatalf("limit %d: %d items of %d, more %v, first %+v, %v", limit, len(r.Items), r.Total, r.More, r.Items[0], err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := st.Search(ctx, Query{Text: "img"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search: %v", err)
	}
}

// Without a finished index the answer says so; it is never "no matches" and
// never reaches the remote.
func TestSearchWithoutIndexNeverLists(t *testing.T) {
	f, src, _ := indexed(t, false)
	if r, err := f.Search(context.Background(), Query{Text: "e"}); err != nil || r.State != SearchBuilding {
		t.Fatalf("building: %+v %v", r, err)
	}
	if r, err := (&Fs{}).Search(context.Background(), Query{Text: "e"}); err != nil || r.State != SearchNone {
		t.Fatalf("no index: %+v %v", r, err)
	}
	g, gsrc, _ := indexed(t, true)
	if r, err := g.Search(context.Background(), Query{Text: "e.txt"}); err != nil || len(r.Items) != 1 {
		t.Fatalf("ready: %+v %v", r, err)
	}
	if n := len(src.lists) + len(src.listRs) + len(gsrc.lists) + len(gsrc.listRs); n != 0 {
		t.Fatalf("search listed the remote %d times", n)
	}
}

func BenchmarkSearch54k(b *testing.B) {
	st := searchStore(b, many(54000))
	for b.Loop() {
		if _, err := st.Search(context.Background(), Query{Text: "img 0123"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListFolder(b *testing.B) {
	st := searchStore(b, many(54000))
	for _, searching := range []bool{false, true} {
		b.Run(fmt.Sprint("searching=", searching), func(b *testing.B) {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				for searching && ctx.Err() == nil {
					st.Search(ctx, Query{Text: "img"})
				}
			}()
			for b.Loop() {
				st.Children("Album 7")
			}
			cancel()
			<-done
		})
	}
}
