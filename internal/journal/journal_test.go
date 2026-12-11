package journal

import (
	"path/filepath"
	"testing"
	"time"
)

func TestEventsPersistAcrossReopenInOrder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.db")
	j, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for i, k := range []string{"start", "exit", "restart"} {
		if err := j.Append(Event{Time: base.Add(time.Duration(i) * time.Second), Kind: k, Subject: "w1"}); err != nil {
			t.Fatal(err)
		}
	}
	j.Close()

	j, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	ev, err := j.Recent(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(ev) != 2 || ev[0].Kind != "restart" || ev[1].Kind != "exit" {
		t.Fatalf("recent = %+v", ev)
	}
}

func TestJournalIsBounded(t *testing.T) {
	j, _ := Open(filepath.Join(t.TempDir(), "s.db"))
	defer j.Close()
	j.max = 10
	for i := 0; i < 25; i++ {
		j.Append(Event{Time: time.Now(), Kind: "x"})
	}
	ev, _ := j.Recent(100)
	if len(ev) != 10 {
		t.Fatalf("kept %d events, want 10", len(ev))
	}
}

func TestSecondOpenFailsFastWhileLocked(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.db")
	j, _ := Open(p)
	defer j.Close()
	start := time.Now()
	if _, err := Open(p); err == nil {
		t.Fatal("database opened twice")
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("second open blocked instead of failing")
	}
}
