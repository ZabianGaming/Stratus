package ondemand

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/cache"
)

// TestOverLimitCleanupFreesOldestAndNeverOpenDirtyOrPinned runs the cache
// cleanup's own steps (Scan, Order, Free) on a real Cloud Files folder
// (ADR-0022): the oldest freeable files are freed, open, unsaved and pinned
// ones keep their data, and a freed file opens again with its content.
func TestOverLimitCleanupFreesOldestAndNeverOpenDirtyOrPinned(t *testing.T) {
	const mb = 1 << 20
	names := []string{"f1", "f2", "f3", "open", "dirty", "pinned"}
	files := map[string]string{}
	for i, n := range names {
		files[n+".bin"] = strings.Repeat(string(rune('a'+i)), mb)
	}
	w, _ := startFixture(t, files)
	ctx := context.Background()
	for _, n := range names {
		if _, err := os.ReadFile(filepath.Join(w.Local, n+".bin")); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * time.Second) // the one read after each download (see lastaccess_test.go)
	// Ages: open, dirty and pinned are the oldest, so a careless cleanup would pick them first.
	base := time.Now().Add(-100 * time.Hour)
	for i, n := range []string{"open", "dirty", "pinned", "f1", "f2", "f3"} {
		setLastAccess(t, filepath.Join(w.Local, n+".bin"), base.Add(time.Duration(i)*time.Hour))
	}
	if out, err := exec.Command("attrib", "+P", filepath.Join(w.Local, "pinned.bin")).CombinedOutput(); err != nil {
		t.Fatalf("attrib: %v %s", err, out)
	}
	h, err := os.Open(filepath.Join(w.Local, "open.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := os.WriteFile(filepath.Join(w.Local, "dirty.bin"), []byte("edited locally"), 0o600); err != nil {
		t.Fatal(err)
	}

	u, err := cache.Scan(w.Name, w.Local, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u.Pinned != mb {
		t.Fatalf("pinned %d, want %d", u.Pinned, mb)
	}
	limit := int64(3 * mb) // downloaded ~5 MB unpinned: free down to 2.7 MB
	if _, need := cache.Plan(u.Files, u.Downloaded, limit); !need {
		t.Fatalf("downloaded %d of limit %d: no cleanup planned", u.Downloaded, limit)
	}
	left := u.Downloaded
	for _, f := range cache.Order(u.Files) {
		if left <= limit*cache.Low/100 {
			break
		}
		if err := w.Free(ctx, f.Rel); err != nil {
			t.Logf("refused %s: %v", f.Rel, err)
			continue
		}
		left -= f.Size
	}
	for _, n := range []string{"open", "dirty", "pinned"} {
		if dehydrated(t, filepath.Join(w.Local, n+".bin")) {
			t.Errorf("%s.bin lost its data", n)
		}
	}
	if !dehydrated(t, filepath.Join(w.Local, "f1.bin")) || !dehydrated(t, filepath.Join(w.Local, "f2.bin")) {
		t.Error("the two oldest freeable files were not freed")
	}
	if dehydrated(t, filepath.Join(w.Local, "f3.bin")) {
		t.Error("f3.bin was freed although the folder was already under 90% of the limit")
	}
	b, err := os.ReadFile(filepath.Join(w.Local, "f1.bin"))
	if err != nil || string(b) != files["f1.bin"] {
		t.Fatalf("freed file did not open again with its content: %v", err)
	}
}
