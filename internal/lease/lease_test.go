package lease

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func setup(t *testing.T) (*pcloudfake.Cloud, *clock, func(device string) *Manager) {
	t.Helper()
	f, srv := pcloudfake.New()
	t.Cleanup(srv.Close)
	clk := &clock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}
	f.Lock(func() { f.Now = clk.now })
	mk := func(device string) *Manager {
		c := pcloudapi.New(srv.URL, "good")
		c.MinInterval = 0
		return &Manager{API: c, Root: 0, Device: device, TTL: time.Minute, Margin: 10 * time.Second,
			Poll: 5 * time.Millisecond}
	}
	return f, clk, mk
}

func TestOnlyOneHolderAtATime(t *testing.T) {
	_, _, mk := setup(t)
	var holders, maxHolders, done int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := mk("pc" + string(rune('a'+i)))
			for r := 0; r < 3; r++ {
				l, err := m.Acquire(context.Background(), "mirror")
				if err != nil {
					t.Error(err)
					return
				}
				n := atomic.AddInt32(&holders, 1)
				for {
					old := atomic.LoadInt32(&maxHolders)
					if n <= old || atomic.CompareAndSwapInt32(&maxHolders, old, n) {
						break
					}
				}
				time.Sleep(3 * time.Millisecond)
				atomic.AddInt32(&holders, -1)
				if err := l.Release(context.Background()); err != nil {
					t.Error(err)
				}
				atomic.AddInt32(&done, 1)
			}
		}(i)
	}
	wg.Wait()
	if maxHolders != 1 || done != 18 {
		t.Fatalf("max concurrent holders %d, completed %d", maxHolders, done)
	}
}

func TestLiveLeaseIsNotBroken(t *testing.T) {
	_, clk, mk := setup(t)
	a, err := mk("a").Acquire(context.Background(), "mirror")
	if err != nil {
		t.Fatal(err)
	}
	clk.add(30 * time.Second) // within TTL
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := mk("b").Acquire(ctx, "mirror"); err == nil {
		t.Fatal("second device acquired a live lease")
	}
	select {
	case <-a.Lost():
		t.Fatal("holder lost a live lease")
	default:
	}
}

func TestExpiredLeaseIsBrokenAndOldHolderNoticesLoss(t *testing.T) {
	_, clk, mk := setup(t)
	a, err := mk("a").Acquire(context.Background(), "mirror")
	if err != nil {
		t.Fatal(err)
	}
	a.stopRenew() // simulate a crashed holder that stopped renewing
	clk.add(time.Minute + 11*time.Second)
	b, err := mk("b").Acquire(context.Background(), "mirror")
	if err != nil {
		t.Fatalf("stale lease not broken: %v", err)
	}
	if err := a.Renew(context.Background()); err == nil {
		t.Fatal("old holder renewed a lease that was broken")
	}
	select {
	case <-a.Lost():
	default:
		t.Fatal("old holder not told it lost the lease")
	}
	// Releasing the old lease (by id) must not remove b's lease.
	a.Release(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := mk("c").Acquire(ctx, "mirror"); err == nil {
		t.Fatal("old holder's release deleted the new holder's lease")
	}
	b.Release(context.Background())
}

func TestRenewalExtendsExpiry(t *testing.T) {
	_, clk, mk := setup(t)
	a, _ := mk("a").Acquire(context.Background(), "mirror")
	a.stopRenew()
	clk.add(50 * time.Second)
	if err := a.Renew(context.Background()); err != nil {
		t.Fatal(err)
	}
	clk.add(50 * time.Second) // 100 s after acquire, 50 s after renewal
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := mk("b").Acquire(ctx, "mirror"); err == nil {
		t.Fatal("renewed lease was broken")
	}
}

func TestMarkerlessLeaseUsesCreationTime(t *testing.T) {
	f, clk, mk := setup(t)
	m := mk("a")
	dir, err := m.leasesDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// A holder that crashed between createfolder and writing its marker.
	if _, err := m.API.CreateFolder(context.Background(), dir, "mirror"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	if _, err := m.Acquire(ctx, "mirror"); err == nil {
		t.Fatal("fresh marker-less lease was broken")
	}
	cancel()
	clk.add(time.Minute + 11*time.Second)
	l, err := m.Acquire(context.Background(), "mirror")
	if err != nil {
		t.Fatalf("stale marker-less lease not broken: %v", err)
	}
	l.Release(context.Background())
	_ = f
}

func TestDroppedCreateResponseNeverYieldsTwoHolders(t *testing.T) {
	f, clk, mk := setup(t)
	m := mk("a")
	m.leasesDir(context.Background())
	f.Lock(func() { f.Drop["createfolder"] = 1 })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err := m.Acquire(ctx, "mirror")
	cancel()
	if err == nil {
		t.Fatal("acquire succeeded without seeing a createfolder result")
	}
	clk.add(time.Minute + 11*time.Second)
	l, err := mk("b").Acquire(context.Background(), "mirror")
	if err != nil {
		t.Fatalf("orphaned lease never became breakable: %v", err)
	}
	l.Release(context.Background())
}

func TestTreeNamesAreSanitized(t *testing.T) {
	f, _, mk := setup(t)
	m := mk(`My PC/..\x`)
	l, err := m.Acquire(context.Background(), "Family Photos/../x")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release(context.Background())
	dir, _ := m.leasesDir(context.Background())
	for _, n := range f.Children(dir) {
		if strings.ContainsAny(n, `/\ .`) {
			t.Fatalf("unsanitized lease name %q", n)
		}
	}
}
