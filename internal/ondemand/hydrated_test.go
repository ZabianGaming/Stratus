package ondemand

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestStatusReportsHydratedBytes: the engine's download counter (fork P-11)
// reaches the agent, which uses it to trigger cache checks (ADR-0022).
func TestStatusReportsHydratedBytes(t *testing.T) {
	w, _ := startFixture(t, map[string]string{"a.bin": strings.Repeat("a", 5000)})
	st, err := w.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before := st.HydratedBytes
	if _, err := os.ReadFile(filepath.Join(w.Local, "a.bin")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err = w.Status(context.Background())
		if err == nil && st.HydratedBytes-before == 5000 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("hydrated_bytes %d -> %d (err %v), want +5000", before, st.HydratedBytes, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
