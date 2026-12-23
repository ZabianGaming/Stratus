package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/cache"
	"pcloudsync/internal/winfs"
)

// Cache settings (ADR-0022). Unset values use the defaults.
type cacheSettings struct {
	NetDriveMaxMB   *int   `json:"netdrive_max_mb,omitempty"`
	NetDriveDir     string `json:"netdrive_dir,omitempty"` // "" = <home>\vfs\<drive name>
	CloudFilesMaxMB *int   `json:"cloudfiles_max_mb,omitempty"`
	// The Network Drive's header store (fork P-15) and its background fill
	// (fork P-16, ADR-0023).
	NetDriveHeaderMB   *int  `json:"netdrive_header_mb,omitempty"`
	NetDriveHeaderFill *bool `json:"netdrive_header_fill,omitempty"`
}

// headerLimitMB is the header store's size in MB (default driveHeaderMB).
func (s settings) headerLimitMB() int {
	if s.Cache.NetDriveHeaderMB != nil {
		return *s.Cache.NetDriveHeaderMB
	}
	return driveHeaderMB
}

// headerFill reports whether the background fill runs (default on).
func (s settings) headerFill() bool {
	return s.Cache.NetDriveHeaderFill == nil || *s.Cache.NetDriveHeaderFill
}

const (
	defaultCacheMB = 2048 // Cloud Files folders
	// defaultDriveCacheMB is the Network Drive's: 5 GB like pCloud Drive's
	// own default, so folders of photos and videos fit (ADR-0023).
	defaultDriveCacheMB = 5120
	minCacheMB          = 256
)

// cloudFilesLimit is the shared limit of downloaded Cloud Files files, in bytes.
func (s settings) cloudFilesLimit() int64 {
	if s.Cache.CloudFilesMaxMB != nil {
		return int64(*s.Cache.CloudFilesMaxMB) << 20
	}
	return defaultCacheMB << 20
}

// netDriveLimit is the Network Drive's cache size in bytes. A cache_max_size
// already in the drive's settings (before ADR-0022) is used when the new
// setting is unset.
func (s settings) netDriveLimit() int64 {
	if s.Cache.NetDriveMaxMB != nil {
		return int64(*s.Cache.NetDriveMaxMB) << 20
	}
	for _, m := range s.Mounts {
		if m.Name == netDriveName && m.CacheMaxSize != "" {
			if n, ok := parseRcloneSize(m.CacheMaxSize); ok {
				return n
			}
		}
	}
	return defaultDriveCacheMB << 20
}

// parseRcloneSize reads sizes like "10G", "512M", "2048K" (binary units, as
// rclone uses them).
func parseRcloneSize(v string) (int64, bool) {
	v = strings.TrimSpace(strings.ToUpper(v))
	mult := int64(1)
	if v != "" {
		switch v[len(v)-1] {
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		}
		if mult != 1 {
			v = v[:len(v)-1]
		}
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int64(n * float64(mult)), true
}

// cleanRoot is one running Cloud Files folder the cleaner watches.
type cleanRoot struct {
	Name, Dir string
	Counter   func(ctx context.Context) (int64, error) // engine hydrated_bytes (fork P-11)
}

type cacheReport struct {
	At          time.Time `json:"at"`
	Freed       int64     `json:"freed"`
	FreedFiles  int       `json:"freed_files"`
	Unfreed     int64     `json:"unfreed"` // bytes that could not be freed (in use, waiting to upload)
	Downloaded  int64     `json:"downloaded"`
	Pinned      int64     `json:"pinned"`
	Limit       int64     `json:"limit"`
	Approximate bool      `json:"approximate"` // Windows does not record last access here
}

// cacheCleaner keeps the downloaded files of all Cloud Files folders under
// one limit (ADR-0022). It checks only when something may have changed: a
// download (the engine's counter moved, up or down), Stratus starting, disk
// space becoming low, Trigger, and once a day. It frees only through the
// engine, which refuses pinned, open and unsaved files.
type cacheCleaner struct {
	limit    int64
	roots    func() []cleanRoot
	free     func(ctx context.Context, root, rel string) error
	scan     func(root, dir string) (cache.Usage, error)
	record   func(event, name, detail string)
	lowSpace func(dir string) bool
	approx   func() bool
	now      func() time.Time
	poll     time.Duration // how often the engines' counters are read (local)
	daily    time.Duration

	mu      sync.Mutex
	last    cacheReport
	kick    chan struct{}
	run     sync.Mutex // a check and Clear never overlap
	once    sync.Once
	seen    map[string]int64
	wasLow  map[string]bool
	checked time.Time
}

func (c *cacheCleaner) init() {
	c.once.Do(func() {
		c.kick = make(chan struct{}, 1)
		c.seen, c.wasLow = map[string]int64{}, map[string]bool{}
	})
}

// Trigger asks for a check; triggers during a check cause one more.
func (c *cacheCleaner) Trigger() {
	c.init()
	select {
	case c.kick <- struct{}{}:
	default:
	}
}

// SetLimit changes the limit (applied live) and checks.
func (c *cacheCleaner) SetLimit(n int64) {
	c.mu.Lock()
	c.limit = n
	c.mu.Unlock()
	c.Trigger()
}

// Last is the most recent check's or Clear's report.
func (c *cacheCleaner) Last() cacheReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

func (c *cacheCleaner) Run(ctx context.Context) {
	c.init()
	c.check(ctx)
	t := time.NewTicker(c.poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.kick:
			c.check(ctx)
		case <-t.C:
			if c.due(ctx) {
				c.check(ctx)
			}
		}
	}
}

// due reads the engines' counters and the disk space: any change means check.
func (c *cacheCleaner) due(ctx context.Context) bool {
	due := c.now().Sub(c.checked) >= c.daily
	for _, r := range c.roots() {
		if n, err := r.Counter(ctx); err == nil {
			if prev, ok := c.seen[r.Name]; !ok || prev != n {
				due = due || ok // a new root's first reading is its baseline
				c.seen[r.Name] = n
			}
		}
		low := c.lowSpace != nil && c.lowSpace(r.Dir)
		if low && !c.wasLow[r.Name] {
			due = true
		}
		c.wasLow[r.Name] = low
	}
	return due
}

func (c *cacheCleaner) check(ctx context.Context) {
	c.run.Lock()
	defer c.run.Unlock()
	c.checked = c.now()
	all, ok := c.scanAll(c.running(ctx, true))
	if !ok {
		return
	}
	c.mu.Lock()
	limit := c.limit
	c.mu.Unlock()
	_, need := cache.Plan(all.Files, all.Downloaded, limit)
	var rep cacheReport
	if need { // a refused file is skipped and the next oldest is tried, down to the target
		rep = c.freeFiles(ctx, cache.Order(all.Files), all, limit, limit*cache.Low/100, "to stay under the cache limit")
	} else {
		rep = c.freeFiles(ctx, nil, all, limit, 0, "")
	}
	if need {
		if left := rep.Downloaded - limit*cache.Low/100; left > 0 {
			rep.Unfreed = left
		}
	}
	c.mu.Lock()
	c.last = rep
	c.mu.Unlock()
}

// Clear frees every downloaded file the engine allows (Settings → Clear cache).
func (c *cacheCleaner) Clear(ctx context.Context) (cacheReport, error) {
	c.init()
	c.run.Lock()
	defer c.run.Unlock()
	all, ok := c.scanAll(c.running(ctx, false)) // Clear runs outside Run: leave seen to it
	if !ok {
		return cacheReport{}, fmt.Errorf("the Cloud Files folders could not be read")
	}
	c.mu.Lock()
	limit := c.limit
	c.mu.Unlock()
	rep := c.freeFiles(ctx, all.Files, all, limit, -1, "(Clear cache)")
	rep.Unfreed = rep.Downloaded
	c.mu.Lock()
	c.last = rep
	c.mu.Unlock()
	return rep, nil
}

// running returns the folders whose engine answers, and records their
// counters (mark: only from the Run goroutine) as covered by the check. A folder whose engine is
// down is skipped for this check: its files can neither be freed nor fairly
// counted against the others (the next trigger retries it).
func (c *cacheCleaner) running(ctx context.Context, mark bool) []cleanRoot {
	var out []cleanRoot
	for _, r := range c.roots() {
		if n, err := r.Counter(ctx); err == nil {
			if mark {
				c.seen[r.Name] = n
			}
			out = append(out, r)
		}
	}
	return out
}

func (c *cacheCleaner) scanAll(roots []cleanRoot) (cache.Usage, bool) {
	var all cache.Usage
	read := false
	for _, r := range roots {
		u, err := c.scan(r.Name, r.Dir)
		if err != nil {
			continue // that folder is retried at the next check
		}
		read = true
		all.Downloaded += u.Downloaded
		all.Pinned += u.Pinned
		all.Files = append(all.Files, u.Files...)
	}
	return all, read || len(roots) == 0
}

// freeFiles frees files one at a time; a refusal skips that file for this
// round. One journal event per root that freed something.
// It stops once the downloaded bytes are at or below target (-1: free all).
func (c *cacheCleaner) freeFiles(ctx context.Context, files []cache.File, all cache.Usage, limit, target int64, why string) cacheReport {
	rep := cacheReport{At: c.now(), Downloaded: all.Downloaded, Pinned: all.Pinned, Limit: limit,
		Approximate: c.approx != nil && c.approx()}
	perRoot := map[string][2]int64{}
	var order []string
	for _, f := range files {
		if ctx.Err() != nil || (target >= 0 && rep.Downloaded <= target) {
			break
		}
		if err := c.free(ctx, f.Root, f.Rel); err != nil {
			continue
		}
		if _, ok := perRoot[f.Root]; !ok {
			order = append(order, f.Root)
		}
		p := perRoot[f.Root]
		perRoot[f.Root] = [2]int64{p[0] + f.Size, p[1] + 1}
		rep.Freed += f.Size
		rep.FreedFiles++
		rep.Downloaded -= f.Size
	}
	for _, root := range order {
		p := perRoot[root]
		if c.record != nil {
			c.record("cache-freed", root, fmt.Sprintf("Freed %s in %s (%d files) %s", humanBytes(p[0]), root, p[1], why))
		}
	}
	return rep
}

func humanBytes(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}

// startCacheCleaner watches the Cloud Files folders of rr (ADR-0022).
func startCacheCleaner(ctx context.Context, cfg settings, rr *rootRunner, rec journalRecorder) *cacheCleaner {
	minFree := cfg.minFree()
	approx := lastAccessOff()
	c := &cacheCleaner{limit: cfg.cloudFilesLimit(), poll: time.Minute, daily: 24 * time.Hour, now: time.Now,
		roots: func() []cleanRoot {
			rr.mu.Lock()
			defer rr.mu.Unlock()
			var out []cleanRoot
			for _, w := range rr.workers {
				w := w
				out = append(out, cleanRoot{Name: w.Name, Dir: w.Local, Counter: func(ctx context.Context) (int64, error) {
					cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
					defer cancel()
					st, err := w.Status(cctx)
					return st.HydratedBytes, err
				}})
			}
			return out
		},
		free: func(ctx context.Context, root, rel string) error {
			rr.mu.Lock()
			w := rr.workers[root]
			rr.mu.Unlock()
			if w == nil {
				return fmt.Errorf("unknown Cloud Files folder %q", root)
			}
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return w.Free(cctx, rel)
		},
		scan: func(root, dir string) (cache.Usage, error) {
			return cache.Scan(root, dir, func() bool { return ctx.Err() != nil })
		},
		record:   rec.Record,
		lowSpace: func(dir string) bool { free, _, err := winfs.FreeBytes(dir); return err == nil && free < minFree },
		approx:   func() bool { return approx },
	}
	go c.Run(ctx)
	return c
}

// lastAccessOff reports whether Windows' last-access updates are turned off
// (fsutil DisableLastAccess 1 or 3): the cleanup order is then approximate.
func lastAccessOff() bool {
	out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "fsutil.exe"), "behavior", "query", "disablelastaccess").Output()
	if err != nil {
		return false
	}
	s := string(out)
	return strings.Contains(s, "= 1") || strings.Contains(s, "= 3")
}
