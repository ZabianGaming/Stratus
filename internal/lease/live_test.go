package lease

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/rcloneconf"
)

// sandboxClient reads the owner-approved sandbox remote. It refuses to run
// unless root_folder_id is set to a non-root folder, so the test can only
// write under "/pCloud Sync Test". The token is never printed.
func sandboxClient(t *testing.T) (*pcloudapi.Client, uint64) {
	t.Helper()
	if os.Getenv("PCS_LIVE") != "1" {
		t.Skip("set PCS_LIVE=1 to run against the pCloud sandbox")
	}
	b, err := os.ReadFile(filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "sandbox", "rclone.conf"))
	if err != nil {
		t.Skip("sandbox config not present")
	}
	secs, err := rcloneconf.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	sec := secs["pcs-sandbox"]
	root, err := strconv.ParseUint(sec["root_folder_id"], 10, 64)
	if err != nil || root == 0 {
		t.Fatal("sandbox remote is not scoped by root_folder_id; refusing")
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(sec["token"]), &tok); err != nil || tok.AccessToken == "" {
		t.Fatal("sandbox token unreadable")
	}
	host := sec["hostname"]
	if host == "" {
		host = "api.pcloud.com"
	}
	c := pcloudapi.New("https://"+host, tok.AccessToken)
	c.MinInterval = 400 * time.Millisecond // ≤ 2.5 req/s for the whole test
	return c, root
}

func cleanupPcs(t *testing.T, c *pcloudapi.Client, root uint64) {
	sb, err := c.ListFolder(context.Background(), root)
	if err != nil {
		t.Logf("cleanup listing failed: %v", err)
		return
	}
	for _, f := range sb.Contents {
		if f.IsFolder && f.Name == ".pcs" {
			if err := c.DeleteFolderRecursive(context.Background(), f.ID); err != nil {
				t.Logf("cleanup delete failed: %v", err)
			}
		}
	}
}

func TestLiveMutualExclusion(t *testing.T) {
	c, root := sandboxClient(t)
	defer cleanupPcs(t, c, root)
	var holders, maxHolders, done int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := &Manager{API: c, Root: root, Device: "live-" + strconv.Itoa(i), TTL: 2 * time.Minute,
				Margin: 30 * time.Second, Poll: 2 * time.Second}
			for r := 0; r < 2; r++ {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
				l, err := m.Acquire(ctx, "live-mutex")
				cancel()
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
				time.Sleep(1500 * time.Millisecond)
				atomic.AddInt32(&holders, -1)
				if err := l.Release(context.Background()); err != nil {
					t.Error(err)
				}
				atomic.AddInt32(&done, 1)
			}
		}(i)
	}
	wg.Wait()
	t.Logf("completed %d holds, max concurrent holders %d", done, maxHolders)
	if maxHolders != 1 || done != 8 {
		t.Fatalf("max concurrent holders %d, completed %d", maxHolders, done)
	}
}

func TestLiveStaleBreakUsesServerClock(t *testing.T) {
	c, root := sandboxClient(t)
	defer cleanupPcs(t, c, root)
	mk := func(d string) *Manager {
		return &Manager{API: c, Root: root, Device: d, TTL: 20 * time.Second, Margin: 5 * time.Second, Poll: 2 * time.Second}
	}
	a, err := mk("live-a").Acquire(context.Background(), "live-stale")
	if err != nil {
		t.Fatal(err)
	}
	a.stopRenew()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	b, err := mk("live-b").Acquire(ctx, "live-stale")
	if err != nil {
		t.Fatal(err)
	}
	waited := time.Since(start)
	t.Logf("stale lease broken after %v", waited.Round(time.Second))
	if waited < 20*time.Second {
		t.Fatalf("lease broken after only %v (TTL 20s + margin 5s)", waited)
	}
	if err := a.Renew(context.Background()); err == nil {
		t.Fatal("broken holder could still renew")
	}
	b.Release(context.Background())
}
