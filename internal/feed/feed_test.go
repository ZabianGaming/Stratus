package feed

import (
	"context"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

type harness struct {
	t     *testing.T
	cloud *pcloudfake.Cloud
	api   *pcloudapi.Client
	wakes chan []string
	mu    sync.Mutex
	ok    map[string]bool
}

func newHarness(t *testing.T) *harness {
	f, srv := pcloudfake.New()
	t.Cleanup(srv.Close)
	c := pcloudapi.New(srv.URL, "good")
	c.MinInterval = 0
	return &harness{t: t, cloud: f, api: c, wakes: make(chan []string, 100), ok: map[string]bool{}}
}

func (h *harness) mkdir(parent uint64, name string) uint64 {
	h.t.Helper()
	md, err := h.api.CreateFolder(context.Background(), parent, name)
	if err != nil {
		h.t.Fatal(err)
	}
	return md.ID
}

func (h *harness) feed(root uint64) *Feed {
	return &Feed{API: h.api, Root: root,
		Wake:    func(n []string) { s := append([]string{}, n...); sort.Strings(s); h.wakes <- s },
		Health:  func(n string, ok bool) { h.mu.Lock(); h.ok[n] = ok; h.mu.Unlock() },
		Backoff: func(int) time.Duration { return 20 * time.Millisecond }}
}

func (h *harness) start(f *Feed) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	h.t.Cleanup(func() { cancel(); <-done })
	h.next("everything at start", strings.Join(f.names(), ","))
}

// next waits for the next wake and checks it.
func (h *harness) next(what, want string) {
	h.t.Helper()
	select {
	case got := <-h.wakes:
		sort.Strings(got)
		if strings.Join(got, ",") != want {
			h.t.Fatalf("%s: woke %v, want %s", what, got, want)
		}
	case <-time.After(3 * time.Second):
		h.t.Fatalf("%s: no wake, want %s", what, want)
	}
}

func (h *harness) quiet(what string) {
	h.t.Helper()
	select {
	case got := <-h.wakes:
		h.t.Fatalf("%s: woke %v, want nothing", what, got)
	case <-time.After(400 * time.Millisecond):
	}
}

func (h *harness) healthy(name string) bool { h.mu.Lock(); defer h.mu.Unlock(); return h.ok[name] }

func TestFeedWakesOnlyPairsContainingTheChange(t *testing.T) {
	h := newHarness(t)
	outside := h.mkdir(0, "Other")
	sandbox := h.mkdir(0, "Sandbox") // the remote's root_folder_id
	drew := h.mkdir(sandbox, "Drew")
	wife := h.mkdir(sandbox, "Wife")
	deep := h.mkdir(h.mkdir(drew, "Photos"), "2026")
	loose := h.mkdir(sandbox, "Loose")
	f := h.feed(sandbox)
	f.Add("drew", "Drew")
	f.Add("wife", "/wife/") // case and slashes as a user might type them
	h.start(f)
	if !h.healthy("drew") || !h.healthy("wife") {
		t.Fatalf("health %v", h.ok)
	}
	f2 := h.cloud
	f2.Event("createfile", map[string]any{"fileid": 1, "parentfolderid": deep, "name": "a.jpg"})
	h.next("file deep in Drew", "drew")
	f2.Event("modifyfile", map[string]any{"fileid": 2, "parentfolderid": wife})
	h.next("file in Wife", "wife")
	f2.Event("createfile", map[string]any{"fileid": 3, "parentfolderid": loose})
	f2.Event("createfile", map[string]any{"fileid": 4, "parentfolderid": outside})
	f2.Event("modifyuserinfo", map[string]any{})
	h.quiet("changes in no sync and above the root")
}

func TestFeedMoveOutWakesTheOldPair(t *testing.T) {
	h := newHarness(t)
	a, b, c := h.mkdir(0, "A"), h.mkdir(0, "B"), h.mkdir(0, "C")
	sub := h.mkdir(a, "sub")
	f := h.feed(0)
	f.Add("a", "A")
	f.Add("b", "B")
	h.start(f)
	h.cloud.Event("modifyfile", map[string]any{"fileid": 7, "parentfolderid": a})
	h.next("edit in A", "a")
	h.cloud.Event("modifyfile", map[string]any{"fileid": 7, "parentfolderid": b})
	h.next("file moved A -> B", "a,b")
	h.cloud.Event("createfile", map[string]any{"fileid": 8, "parentfolderid": sub})
	h.next("file in A/sub (sub's parent learned)", "a")
	h.cloud.Event("modifyfolder", map[string]any{"folderid": sub, "parentfolderid": c, "isfolder": true})
	h.next("folder moved A -> C (outside)", "a")
}

func TestFeedIgnoresLeaseFolder(t *testing.T) {
	h := newHarness(t)
	pcs := h.mkdir(0, ".pcs")
	lock := h.mkdir(pcs, "lease-x")
	f := h.feed(0)
	f.Ignore = []uint64{pcs}
	f.Add("mirror", "") // the whole account
	h.start(f)
	h.cloud.Event("createfolder", map[string]any{"folderid": 999, "parentfolderid": lock, "isfolder": true})
	h.cloud.Event("deletefolder", map[string]any{"folderid": lock, "parentfolderid": pcs, "isfolder": true})
	h.quiet("lease traffic")
	h.cloud.Event("createfile", map[string]any{"fileid": 5, "parentfolderid": 0})
	h.next("a file at the top", "mirror")
}

func TestFeedIgnoresALeaseFolderCreatedLater(t *testing.T) {
	h := newHarness(t)
	f := h.feed(0)
	f.Lease, f.LeaseRoot = true, 0
	f.Add("mirror", "")
	h.start(f)
	pcs := h.mkdir(0, ".pcs") // the first run anywhere creates it
	h.mkdir(pcs, "lease-pc2")
	h.quiet("the lease folder appearing, then another PC taking its turn")
	h.cloud.Event("createfile", map[string]any{"fileid": 5, "parentfolderid": 0})
	h.next("a real change", "mirror")
}

func TestFeedCoalescesABurst(t *testing.T) {
	h := newHarness(t)
	a := h.mkdir(0, "A")
	f := h.feed(0)
	f.Add("a", "A")
	h.cloud.Lock(func() { h.cloud.BlockFor = 300 * time.Millisecond })
	h.start(f)
	for i := 0; i < 100; i++ {
		h.cloud.Event("createfile", map[string]any{"fileid": 100 + i, "parentfolderid": a})
	}
	n := 0
	deadline := time.After(1500 * time.Millisecond)
	for done := false; !done; {
		select {
		case <-h.wakes:
			n++
		case <-deadline:
			done = true
		}
	}
	if n < 1 || n > 3 {
		t.Fatalf("100 events woke %d times", n)
	}
}

func TestFeedUnknownDeletedFolderWakesEverything(t *testing.T) {
	h := newHarness(t)
	h.mkdir(0, "A")
	h.mkdir(0, "B")
	f := h.feed(0)
	f.Add("a", "A")
	f.Add("b", "B")
	h.start(f)
	h.cloud.Event("deletefile", map[string]any{"fileid": 8, "parentfolderid": 4242}) // folder already gone
	h.next("cannot place", "a,b")
}

func TestFeedErrorsWakeAllAndReportUnhealthy(t *testing.T) {
	h := newHarness(t)
	h.mkdir(0, "A")
	f := h.feed(0)
	f.Add("a", "A")
	h.start(f)
	h.cloud.Lock(func() { h.cloud.DiffError, h.cloud.DiffErrors = 5000, 3 })
	h.next("feed error", "a")
	time.Sleep(30 * time.Millisecond)
	// Recovered: a fresh position, everything woken once more, healthy again.
	h.next("recovered", "a")
	deadline := time.Now().Add(2 * time.Second)
	for !h.healthy("a") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !h.healthy("a") {
		t.Fatal("not healthy after recovery")
	}
}

func TestFeedBacksOffOnErrors(t *testing.T) {
	h := newHarness(t)
	h.cloud.Lock(func() { h.cloud.DiffError, h.cloud.DiffErrors = 5000, 1000 }) // every diff fails at once
	var mu sync.Mutex
	var ns []int
	f := h.feed(0)
	f.Add("a", "")
	f.Backoff = func(n int) time.Duration { mu.Lock(); ns = append(ns, n); mu.Unlock(); return 50 * time.Millisecond }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	time.Sleep(500 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if calls := h.cloud.Count("diff"); calls > 12 {
		t.Fatalf("%d diff calls in 0.5 s: no backoff", calls)
	}
	if len(ns) < 3 || ns[0] != 0 || ns[2] != 2 {
		t.Fatalf("backoff steps %v", ns)
	}
	if h.healthy("a") {
		t.Fatal("healthy without a feed")
	}
}

func TestFeedGapWakesEverything(t *testing.T) {
	h := newHarness(t)
	h.mkdir(0, "A")
	var mu sync.Mutex
	clock := time.Now()
	f := h.feed(0)
	f.Add("a", "A")
	f.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clock }
	h.start(f)
	mu.Lock()
	clock = clock.Add(11 * time.Minute) // the PC slept
	mu.Unlock()
	h.next("after a long silence", "a")
}

func TestFeedPairWithoutFolderStaysOnInterval(t *testing.T) {
	h := newHarness(t)
	h.mkdir(0, "A")
	f := h.feed(0)
	f.Add("a", "A")
	f.Add("new", "NotYet") // its first sync creates it
	h.start(f)
	if !h.healthy("a") || h.healthy("new") {
		t.Fatalf("health %v", h.ok)
	}
}

func TestFeedStopsWithContext(t *testing.T) {
	h := newHarness(t)
	h.cloud.Lock(func() { h.cloud.BlockFor = time.Minute })
	f := h.feed(0)
	f.Add("a", "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	h.next("start", "a")
	time.Sleep(100 * time.Millisecond) // now waiting in a long-poll
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("did not stop while waiting for changes")
	}
}

func TestFeedWaitsLongAfterTheTokenIsRefused(t *testing.T) {
	h := newHarness(t)
	h.cloud.Lock(func() { h.cloud.Token = "revoked" })
	f := h.feed(0)
	f.Add("a", "")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	time.Sleep(500 * time.Millisecond)
	cancel()
	<-done
	if calls := h.cloud.Count("diff"); calls != 1 {
		t.Fatalf("%d diff calls with a refused token, want 1 (then a long wait)", calls)
	}
}
