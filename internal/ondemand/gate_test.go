package ondemand

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeEngine mimics the fork's gate: writes leave only while it is open.
type fakeEngine struct {
	mu      sync.Mutex
	waiting int
	open    bool
	active  int
	events  []string
	lease   *fakeLease
}

func (f *fakeEngine) Status(context.Context) (Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.open && f.waiting > 0 {
		if f.lease == nil || !f.lease.held() {
			f.events = append(f.events, "WRITE WITHOUT LEASE")
		}
		f.waiting-- // one write goes out per poll
		f.events = append(f.events, "write")
	}
	st := Status{WriteGate: "closed", WritesWaiting: f.waiting}
	if f.open {
		st.WriteGate = "open"
	}
	for i := 0; i < f.active; i++ {
		st.Active = append(st.Active, struct {
			Operation string `json:"operation"`
		}{"upload"})
	}
	if f.active > 0 {
		f.active--
	}
	return st, nil
}

func (f *fakeEngine) SetWriteGate(_ context.Context, open bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open = open
	f.events = append(f.events, map[bool]string{true: "open", false: "close"}[open])
	return nil
}

type fakeLease struct {
	mu       sync.Mutex
	acquired bool
	lost     chan struct{}
	log      *[]string
	eng      *fakeEngine
}

func (l *fakeLease) held() bool            { l.mu.Lock(); defer l.mu.Unlock(); return l.acquired }
func (l *fakeLease) Lost() <-chan struct{} { return l.lost }
func (l *fakeLease) Release(context.Context) error {
	l.eng.mu.Lock()
	defer l.eng.mu.Unlock()
	if l.eng.open {
		l.eng.events = append(l.eng.events, "RELEASED WHILE OPEN")
	}
	l.mu.Lock()
	l.acquired = false
	l.mu.Unlock()
	l.eng.events = append(l.eng.events, "release")
	return nil
}

func run(t *testing.T, eng *fakeEngine, acquire func(context.Context) (Held, error), d time.Duration) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	g := &GateController{T: eng, Acquire: acquire, Poll: 5 * time.Millisecond, MaxHold: time.Second}
	g.Run(ctx)
	eng.mu.Lock()
	defer eng.mu.Unlock()
	return append([]string(nil), eng.events...)
}

func TestGateWritesOnlyWhileHoldingLease(t *testing.T) {
	eng := &fakeEngine{waiting: 3}
	acquire := func(context.Context) (Held, error) {
		l := &fakeLease{acquired: true, lost: make(chan struct{}), eng: eng}
		eng.mu.Lock()
		eng.lease = l
		eng.events = append(eng.events, "acquire")
		eng.mu.Unlock()
		return l, nil
	}
	ev := strings.Join(run(t, eng, acquire, 300*time.Millisecond), ",")
	if strings.Contains(ev, "WITHOUT") || strings.Contains(ev, "WHILE OPEN") {
		t.Fatalf("unsafe order: %s", ev)
	}
	if !strings.HasPrefix(ev, "acquire,open,write,write,write") || !strings.Contains(ev, "close,release") {
		t.Fatalf("unexpected sequence: %s", ev)
	}
	if strings.Count(ev, "acquire") != 1 {
		t.Fatalf("lease taken again with nothing to write: %s", ev)
	}
}

func TestGateBusyLeaseKeepsWritesWaiting(t *testing.T) {
	eng := &fakeEngine{waiting: 2}
	ev := run(t, eng, func(context.Context) (Held, error) { return nil, errors.New("busy") }, 60*time.Millisecond)
	for _, e := range ev {
		if e == "open" || e == "write" {
			t.Fatalf("gate opened without the lease: %v", ev)
		}
	}
	if eng.waiting != 2 {
		t.Fatal("writes were lost")
	}
}

func TestGateClosesWhenLeaseLost(t *testing.T) {
	eng := &fakeEngine{waiting: 1000}
	l := &fakeLease{acquired: true, lost: make(chan struct{}), eng: eng}
	var once sync.Once
	acquire := func(context.Context) (Held, error) {
		if !l.held() {
			return nil, errors.New("busy") // another PC took over
		}
		eng.mu.Lock()
		eng.lease = l
		eng.mu.Unlock()
		time.AfterFunc(30*time.Millisecond, func() {
			once.Do(func() { l.mu.Lock(); l.acquired = false; l.mu.Unlock(); close(l.lost) })
		})
		return l, nil
	}
	run(t, eng, acquire, 120*time.Millisecond)
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.open {
		t.Fatal("gate left open after the lease was lost")
	}
	// Loss is noticed at the next poll at the latest: at most one write in between.
	if n := strings.Count(strings.Join(eng.events, ","), "WRITE WITHOUT LEASE"); n > 1 {
		t.Fatalf("kept writing after lease loss (%d): %v", n, eng.events)
	}
}

func TestGateWaitsForInFlightTransfersBeforeRelease(t *testing.T) {
	eng := &fakeEngine{waiting: 1, active: 4}
	acquire := func(context.Context) (Held, error) {
		l := &fakeLease{acquired: true, lost: make(chan struct{}), eng: eng}
		eng.mu.Lock()
		eng.lease = l
		eng.mu.Unlock()
		return l, nil
	}
	run(t, eng, acquire, 200*time.Millisecond)
	if eng.active != 0 {
		t.Fatal("released while transfers were still running")
	}
}

func TestGatePausedNeverOpens(t *testing.T) {
	eng := &fakeEngine{waiting: 3}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	g := &GateController{T: eng, Acquire: NoLease, Paused: func() bool { return true }, Poll: 5 * time.Millisecond}
	g.Run(ctx)
	if eng.waiting != 3 || len(eng.events) != 0 {
		t.Fatalf("paused root wrote to the cloud: %v", eng.events)
	}
}

func TestGatePauseClosesOpenGate(t *testing.T) {
	eng := &fakeEngine{waiting: 1000}
	var mu sync.Mutex
	paused := false
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	g := &GateController{T: eng, Acquire: NoLease, Poll: 5 * time.Millisecond, MaxHold: time.Minute,
		Paused: func() bool { mu.Lock(); defer mu.Unlock(); return paused }}
	go func() {
		time.Sleep(60 * time.Millisecond)
		mu.Lock()
		paused = true
		mu.Unlock()
	}()
	g.Run(ctx)
	eng.mu.Lock()
	defer eng.mu.Unlock()
	ev := strings.Join(eng.events, ",")
	if !strings.HasPrefix(ev, "open,") || !strings.Contains(ev, "write") || !strings.HasSuffix(ev, "close") {
		t.Fatalf("unexpected sequence: %s", ev)
	}
	if after := ev[strings.LastIndex(ev, "close"):]; strings.Contains(after, "write") || strings.Contains(after, "open") {
		t.Fatalf("writes after pause: %s", ev)
	}
	if eng.open {
		t.Fatal("gate left open while paused")
	}
}
