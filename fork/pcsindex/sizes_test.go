package pcsindex

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

func sizes(t testing.TB, st *Store, id string) Sizes {
	t.Helper()
	r, err := st.Sizes(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if r.Gone {
		return r
	}
	sum, files, folders := r.RestSize, 0, 0
	for _, it := range r.Items {
		sum += it.Size
		if it.Folder {
			files, folders = files+it.Files, folders+it.Folders+1
		} else {
			files++
		}
	}
	if sum != r.Total.Size || r.RestItems == 0 && (files != r.Total.Files || folders != r.Total.Folders) {
		t.Fatalf("%q: the rows hold %d bytes, %d files, %d folders; the folder %+v", id, sum, files, folders, r.Total)
	}
	return r
}

func rowNames(r Sizes) (out []string) {
	for _, it := range r.Items {
		out = append(out, fmt.Sprintf("%s=%d", it.Name, it.Size))
	}
	return out
}

func TestSizesAddUpNestedFolders(t *testing.T) {
	st := searchStore(t, append(library(),
		Item{ID: "d3", Parent: "d0", Folder: true, Name: "Empty", Modified: t0},
		Item{ID: "f7", Parent: "d1", Name: "unknown size", Size: -1, Modified: t0},
		// Not under the top: a missing parent, and two folders inside each other.
		Item{ID: "f8", Parent: "d99", Name: "lost", Size: 1 << 40, Modified: t0},
		Item{ID: "d8", Parent: "d9", Folder: true, Name: "loop a", Modified: t0},
		Item{ID: "d9", Parent: "d8", Folder: true, Name: "loop b", Modified: t0},
		Item{ID: "f9", Parent: "d9", Name: "looped", Size: 1 << 40, Modified: t0}))
	r := sizes(t, st, "")
	want := []string{"Beach Trips=903000", "beach notes.pdf=50", "Café menu.txt=10", "backup.zip=10", "noextension=10", "Empty=0"}
	if got := rowNames(r); r.Remote != "" || r.State != SearchReady || !slices.Equal(got, want) {
		t.Fatalf("top %q, want %q", got, want)
	}
	if trips := r.Items[0]; trips.ID != "d1" || !trips.Folder || trips.Files != 3 || trips.Folders != 1 {
		t.Fatalf("nested folder %+v", trips)
	}
	if r := sizes(t, st, "d2"); r.Remote != "Beach Trips/2015" || !slices.Equal(rowNames(r), []string{"beach.mp4=900000", "Beach-Sunset 01.JPG=3000"}) {
		t.Fatalf("2015: %+v", r)
	}
	if r := sizes(t, st, "d3"); r.Items == nil || len(r.Items) != 0 || r.Total.Size != 0 || r.Gone {
		t.Fatalf("empty folder: %+v", r)
	}
	for _, id := range []string{"d8", "d77", "f1"} { // in a loop, unknown, a file
		if r := sizes(t, st, id); !r.Gone {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

func TestSizesFollowMovesAndDeletes(t *testing.T) {
	st := searchStore(t, library())
	if err := st.Put(Item{ID: "d2", Parent: "d0", Folder: true, Name: "Old", Modified: t0}); err != nil {
		t.Fatal(err)
	}
	if r := sizes(t, st, ""); rowNames(r)[0] != "Old=903000" || r.Total.Size != 903080 || sizes(t, st, "d1").Total.Size != 0 {
		t.Fatalf("after a move: %+v", r)
	}
	// The ID still finds the folder at its new place.
	if r := sizes(t, st, "d2"); r.Remote != "Old" {
		t.Fatalf("moved folder: %+v", r)
	}
	if err := st.Remove("d2"); err != nil {
		t.Fatal(err)
	}
	if r := sizes(t, st, ""); r.Total.Size != 80 || !sizes(t, st, "d2").Gone {
		t.Fatalf("after a delete: %+v", r)
	}
}

func TestSizesListTheLargestAndTheRest(t *testing.T) {
	var items []Item
	for i := 1; i <= 500; i++ {
		items = append(items, Item{ID: fmt.Sprint("f", i), Parent: "d0", Name: fmt.Sprint("n", i), Size: int64(i), Modified: t0})
	}
	st := searchStore(t, items)
	r := sizes(t, st, "")
	if len(r.Items) != 200 || r.Items[0].Size != 500 || r.Items[199].Size != 301 || r.RestItems != 300 || r.RestSize != 300*301/2 || r.Total.Files != 500 {
		t.Fatalf("%d items, rest %d of %d bytes, total %+v", len(r.Items), r.RestItems, r.RestSize, r.Total)
	}
	st = searchStore(t, many(3000))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := st.Sizes(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}

// Without a finished index the answer says so; it never shows zeros as sizes
// and never reaches the remote.
func TestSizesWithoutIndexNeverList(t *testing.T) {
	f, src, _ := indexed(t, false)
	if r, err := f.Sizes(context.Background(), ""); err != nil || r.State != SearchBuilding {
		t.Fatalf("building: %+v %v", r, err)
	}
	if r, err := (&Fs{}).Sizes(context.Background(), ""); err != nil || r.State != SearchNone {
		t.Fatalf("no index: %+v %v", r, err)
	}
	g, gsrc, _ := indexed(t, true)
	if r, err := g.Sizes(context.Background(), ""); err != nil || r.State != SearchReady || len(r.Items) == 0 {
		t.Fatalf("ready: %+v %v", r, err)
	}
	if n := len(src.lists) + len(src.listRs) + len(gsrc.lists) + len(gsrc.listRs); n != 0 {
		t.Fatalf("sizes listed the remote %d times", n)
	}
}

func BenchmarkSizes54k(b *testing.B) {
	st := searchStore(b, many(54000))
	for _, id := range []string{"", "d7"} {
		b.Run("folder="+id, func(b *testing.B) {
			for b.Loop() {
				if _, err := st.Sizes(context.Background(), id); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkListWhileSizing(b *testing.B) {
	st := searchStore(b, many(54000))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			st.Sizes(ctx, "")
		}
	}()
	time.Sleep(10 * time.Millisecond)
	for b.Loop() {
		st.Children("Album 7")
	}
	cancel()
	<-done
}
