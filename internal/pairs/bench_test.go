package pairs

// Phase 5 scaling benchmark for folder pairs / the full mirror (local fixtures:
// the "cloud" is a local folder, so this measures bisync's own cost: listing,
// comparing and baseline handling, without network time).
//
//	PCS_BENCH=1 go test -run TestBenchPairScaling -timeout 120m -v ./internal/pairs
//	PCS_BENCH_SIZES=1000,10000,85000 (default)

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBenchPairScaling(t *testing.T) {
	if os.Getenv("PCS_BENCH") != "1" {
		t.Skip("set PCS_BENCH=1")
	}
	sizes := []int{1000, 10000, 85000}
	if s := os.Getenv("PCS_BENCH_SIZES"); s != "" {
		sizes = nil
		for _, f := range strings.Split(s, ",") {
			n, _ := strconv.Atoi(f)
			sizes = append(sizes, n)
		}
	}
	var rows []string
	long := func(g *rig, op Op) Result {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		return g.r.Execute(ctx, op)
	}
	for _, n := range sizes {
		g := newRig(t, TwoWay, "")
		// 100 files per folder, ~1 KiB each, like a document library's spread.
		payload := strings.Repeat("d", 1000)
		for i := 0; i < n; i++ {
			put(t, g.local, fmt.Sprintf("d%04d/f%05d.txt", i/100, i), payload+strconv.Itoa(i))
		}
		start := time.Now()
		if res := long(g, Init); res.Outcome != OK {
			t.Fatalf("init %d: %+v", n, res)
		}
		initDur := time.Since(start)

		var idle []time.Duration
		for i := 0; i < 3; i++ {
			start = time.Now()
			if res := long(g, Run); res.Outcome != OK {
				t.Fatalf("idle run %d: %+v", n, res)
			}
			idle = append(idle, time.Since(start))
		}
		for i := 0; i < 50; i++ { // a typical 5-minute batch of edits on both sides
			put(t, g.local, fmt.Sprintf("d%04d/f%05d.txt", i, i*100), "edited locally "+strconv.Itoa(i))
			put(t, g.remote, fmt.Sprintf("d%04d/f%05d.txt", i, i*100+1), "edited in cloud "+strconv.Itoa(i))
		}
		start = time.Now()
		if res := long(g, Run); res.Outcome != OK {
			t.Fatalf("change run %d: %+v", n, res)
		}
		change := time.Since(start)
		lst, _ := filepath.Glob(filepath.Join(g.r.WorkDir, "*.path1.lst"))
		var lstSize int64
		if len(lst) == 1 {
			fi, _ := os.Stat(lst[0])
			lstSize = fi.Size()
		}
		row := fmt.Sprintf("| %d | %s | %s / %s / %s | %s | %.1f MB |", n, initDur.Round(time.Millisecond),
			idle[0].Round(time.Millisecond), idle[1].Round(time.Millisecond), idle[2].Round(time.Millisecond),
			change.Round(time.Millisecond), float64(lstSize)/1e6)
		t.Log(row)
		rows = append(rows, row)
		os.RemoveAll(g.local)
		os.RemoveAll(g.remote)
	}
	t.Logf("\n%s %s/%s, %d CPUs\n| Files | Init (resync) | No-change run x3 | Run with 100 changes | Listing size |\n|---|---|---|---|---|\n%s",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), strings.Join(rows, "\n"))
}
