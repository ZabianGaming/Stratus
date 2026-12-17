package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/cache"
	"pcloudsync/internal/mount"
)

// cleanRig is a cleaner over fake roots: counters, scans and frees are
// in memory, and every scan is counted.
type cleanRig struct {
	mu       sync.Mutex
	counter  map[string]int64
	files    map[string][]cache.File // per root, unpinned downloaded files
	refuse   map[string]bool         // "root/rel" the engine refuses to free
	freed    []string
	events   []string
	scans    int32
	low      bool
	scanWait chan struct{} // non-nil: each scan waits for a receive
	c        *cacheCleaner
}

func newCleanRig(t *testing.T, limit int64, roots ...string) *cleanRig {
	r := &cleanRig{counter: map[string]int64{}, files: map[string][]cache.File{}, refuse: map[string]bool{}}
	var rs []cleanRoot
	for _, n := range roots {
		n := n
		rs = append(rs, cleanRoot{Name: n, Dir: `C:\fake\` + n, Counter: func(context.Context) (int64, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.counter[n], nil
		}})
	}
	r.c = &cacheCleaner{limit: limit, poll: 5 * time.Millisecond, daily: time.Hour, now: time.Now,
		roots: func() []cleanRoot { return rs },
		scan: func(root, dir string) (cache.Usage, error) {
			atomic.AddInt32(&r.scans, 1)
			if r.scanWait != nil {
				<-r.scanWait
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			u := cache.Usage{}
			for _, f := range r.files[root] {
				u.Downloaded += f.Size
				u.Files = append(u.Files, f)
			}
			return u, nil
		},
		free: func(_ context.Context, root, rel string) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.refuse[root+"/"+rel] {
				r.freed = append(r.freed, "refused:"+root+"/"+rel)
				return errors.New("file is open")
			}
			r.freed = append(r.freed, root+"/"+rel)
			var keep []cache.File
			for _, f := range r.files[root] {
				if f.Rel != rel {
					keep = append(keep, f)
				}
			}
			r.files[root] = keep
			return nil
		},
		record: func(event, name, detail string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.events = append(r.events, event+"|"+name+"|"+detail)
		},
		lowSpace: func(string) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.low },
	}
	return r
}

func (r *cleanRig) add(root, rel string, size int64, age time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files[root] = append(r.files[root], cache.File{Root: root, Rel: rel, Size: size, LastAccess: time.Now().Add(-age)})
}

func (r *cleanRig) set(f func()) { r.mu.Lock(); f(); r.mu.Unlock() }

func (r *cleanRig) run(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func (r *cleanRig) scanCount() int { return int(atomic.LoadInt32(&r.scans)) }

// waitScans waits until at least n scans (one per root per check) happened.
func (r *cleanRig) waitScans(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for r.scanCount() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d scans, want %d", r.scanCount(), n)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestCleanerChecksOnlyWhenCounterChanges(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	r.run(t)
	r.waitScans(t, 1)                 // the start check
	time.Sleep(60 * time.Millisecond) // about 10 polls with nothing downloaded
	if n := r.scanCount(); n != 1 {
		t.Fatalf("%d scans while nothing downloaded, want 1 (start only)", n)
	}
	r.set(func() { r.counter["photos"] += 1 << 20 })
	r.waitScans(t, 2)
	time.Sleep(30 * time.Millisecond)
	if n := r.scanCount(); n != 2 {
		t.Fatalf("%d scans after one download, want 2", n)
	}
}

func TestCleanerChecksWhenCounterGoesDown(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	r.set(func() { r.counter["photos"] = 5000 })
	r.run(t)
	r.waitScans(t, 1)
	time.Sleep(20 * time.Millisecond)
	r.set(func() { r.counter["photos"] = 0 }) // the engine restarted
	r.waitScans(t, 2)
}

func TestCleanerFreesOldestAcrossRootsAndRecordsOneEventPerRoot(t *testing.T) {
	r := newCleanRig(t, 1000, "photos", "docs")
	r.add("photos", "old1.jpg", 300, 96*time.Hour)
	r.add("docs", "old2.pdf", 300, 72*time.Hour)
	r.add("photos", "new.jpg", 400, time.Hour)
	r.run(t) // 1000 of 1000 > 95%: free down to 900 → old1 (700)
	r.waitScans(t, 2)
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		n := len(r.events)
		r.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.Join(r.freed, ",") != "photos/old1.jpg" {
		t.Fatalf("freed %v, want only the oldest (photos/old1.jpg)", r.freed)
	}
	if len(r.events) != 1 || !strings.HasPrefix(r.events[0], "cache-freed|photos|Freed 300 B in photos (1 files) to stay under the cache limit") {
		t.Fatalf("events %v", r.events)
	}
}

func TestCleanerDoesNotRetryRefusedFilesInOneCheck(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	r.add("photos", "a", 600, 3*time.Hour)
	r.add("photos", "b", 600, 2*time.Hour)
	r.set(func() { r.refuse["photos/a"], r.refuse["photos/b"] = true, true })
	r.run(t)
	r.waitScans(t, 1)
	time.Sleep(40 * time.Millisecond)
	r.mu.Lock()
	freed := strings.Join(r.freed, ",")
	r.mu.Unlock()
	if freed != "refused:photos/a,refused:photos/b" {
		t.Fatalf("free calls %q, want each file tried once", freed)
	}
	rep := r.c.Last()
	if rep.Freed != 0 || rep.Unfreed != 1200-900 {
		t.Fatalf("report %+v, want nothing freed and 300 B left above the target", rep)
	}
}

func TestCleanerTriggersCoalesce(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	r.scanWait = make(chan struct{})
	r.run(t)
	r.scanWait <- struct{}{} // the start check's scan
	r.waitScans(t, 1)
	r.c.Trigger()
	r.waitScans(t, 2) // the second check is inside its scan
	for i := 0; i < 5; i++ {
		r.c.Trigger()
	}
	r.scanWait <- struct{}{} // finish the second check
	r.scanWait <- struct{}{} // exactly one more check for the 5 triggers
	select {
	case r.scanWait <- struct{}{}:
		t.Fatal("a fourth check ran: triggers during a check must coalesce into one")
	case <-time.After(100 * time.Millisecond):
	}
	if n := r.scanCount(); n != 3 {
		t.Fatalf("%d scans, want 3", n)
	}
}

func TestCleanerDailyCheck(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	var mu sync.Mutex
	clock := time.Now()
	r.c.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	r.run(t)
	r.waitScans(t, 1)
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	clock = clock.Add(25 * time.Hour)
	mu.Unlock()
	r.waitScans(t, 2)
}

func TestCleanerLowSpaceChecksOnce(t *testing.T) {
	r := newCleanRig(t, 1000, "photos")
	r.run(t)
	r.waitScans(t, 1)
	r.set(func() { r.low = true })
	r.waitScans(t, 2)
	time.Sleep(40 * time.Millisecond)
	if n := r.scanCount(); n != 2 {
		t.Fatalf("%d scans while space stays low, want 2 (once when it became low)", n)
	}
}

func TestClearFreesAllUnpinnedAndReportsKept(t *testing.T) {
	r := newCleanRig(t, 1<<30, "photos")
	r.add("photos", "a", 100, time.Hour)
	r.add("photos", "open", 200, time.Hour)
	r.set(func() { r.refuse["photos/open"] = true })
	rep, err := r.c.Clear(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Freed != 100 || rep.FreedFiles != 1 || rep.Unfreed != 200 {
		t.Fatalf("report %+v, want 100 freed and 200 kept", rep)
	}
}

func TestCacheLimitsDefaultsAndLegacy(t *testing.T) {
	var s settings
	if s.cloudFilesLimit() != 2048<<20 || s.netDriveLimit() != 5120<<20 {
		t.Fatalf("defaults %d %d", s.cloudFilesLimit(), s.netDriveLimit())
	}
	s.Mounts = append(s.Mounts, mountWithCache("10G"))
	if s.netDriveLimit() != 10<<30 {
		t.Fatalf("legacy cache_max_size 10G gave %d", s.netDriveLimit())
	}
	mb := 512
	s.Cache.NetDriveMaxMB = &mb
	if s.netDriveLimit() != 512<<20 {
		t.Fatalf("setting gave %d", s.netDriveLimit())
	}
}

// The drive's volume serial is fixed per Stratus home and drive (ADR-0023),
// so Windows sees the same disk after every restart.
func TestDriveVolumeSerialIsStable(t *testing.T) {
	a := driveVolumeSerial(`C:\Users\x\AppData\Local\PcloudSync\agent`, "pcloud")
	if a == 0 || a != driveVolumeSerial(`C:\Users\x\AppData\Local\PcloudSync\agent`, "pcloud") {
		t.Fatalf("serial %x not stable or zero", a)
	}
	if a == driveVolumeSerial(`C:\Users\x\AppData\Local\PcloudSync-test`, "pcloud") {
		t.Fatal("a test home must get its own serial")
	}
	if a != driveVolumeSerial(`c:\users\x\appdata\local\pcloudsync\agent\`, "pcloud") {
		t.Fatal("the same folder written differently must give the same serial")
	}
}

func mountWithCache(size string) mount.Mount {
	return mount.Mount{Name: netDriveName, Remote: "pcs:", Letter: "P", CacheMaxSize: size}
}
