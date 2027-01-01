package supervisor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch os.Getenv("PCS_SUP_ROLE") {
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "crash":
		os.Exit(3)
	case "restart":
		os.Exit(75)
	case "quit":
		os.Exit(76)
	}
	os.Exit(m.Run())
}

func helper(role string) func(context.Context) *exec.Cmd {
	return func(ctx context.Context) *exec.Cmd {
		c := exec.CommandContext(ctx, os.Args[0])
		c.Env = append(os.Environ(), "PCS_SUP_ROLE="+role)
		return c
	}
}

type memLog struct {
	mu sync.Mutex
	ev []string
}

func (l *memLog) Record(kind, subject, detail string) {
	l.mu.Lock()
	l.ev = append(l.ev, kind)
	l.mu.Unlock()
}

func (l *memLog) count(kind string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, k := range l.ev {
		if k == kind {
			n++
		}
	}
	return n
}

func fast() Policy {
	return Policy{InitialBackoff: 200 * time.Millisecond, MaxBackoff: time.Second, StableAfter: 10 * time.Second,
		BreakerFailures: 3, BreakerWindow: time.Minute, Cooldown: time.Hour,
		HealthEvery: 200 * time.Millisecond, HealthTimeout: 100 * time.Millisecond}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool, what string) {
	t.Helper()
	end := time.Now().Add(d)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestKilledWorkerIsRestartedQuickly(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, Spec{Name: "w", Command: helper("sleep")})
	waitFor(t, 5*time.Second, func() bool { return s.Status()["w"].PID != 0 }, "first start")
	first := s.Status()["w"].PID
	p, _ := os.FindProcess(first)
	killed := time.Now()
	p.Kill()
	waitFor(t, 15*time.Second, func() bool { st := s.Status()["w"]; return st.PID != 0 && st.PID != first }, "restart")
	if d := time.Since(killed); d > 15*time.Second {
		t.Fatalf("recovery took %v", d)
	}
	if log.count("worker-exit") != 1 || s.Status()["w"].Restarts != 1 {
		t.Fatalf("exit not recorded once: %v restarts=%d", log.ev, s.Status()["w"].Restarts)
	}
}

func TestCrashLoopTripsBreakerAndStopsRestarting(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, Spec{Name: "w", Command: helper("crash")})
	waitFor(t, 10*time.Second, func() bool { return s.Status()["w"].State == Degraded }, "breaker")
	starts := log.count("worker-start")
	time.Sleep(1500 * time.Millisecond)
	if log.count("worker-start") != starts {
		t.Fatal("restarted while the breaker was open")
	}
	if log.count("breaker-open") != 1 {
		t.Fatalf("breaker trip not recorded: %v", log.ev)
	}
}

func TestHungWorkerIsKilledAndRestarted(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	healthy := true
	go s.Run(ctx, Spec{Name: "w", Command: helper("sleep"), Health: func(context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if healthy {
			return nil
		}
		return errors.New("no progress")
	}})
	waitFor(t, 5*time.Second, func() bool { return s.Status()["w"].PID != 0 }, "start")
	first := s.Status()["w"].PID
	mu.Lock()
	healthy = false
	mu.Unlock()
	waitFor(t, 10*time.Second, func() bool { return log.count("worker-unhealthy") > 0 }, "unhealthy detection")
	mu.Lock()
	healthy = true
	mu.Unlock()
	waitFor(t, 10*time.Second, func() bool { st := s.Status()["w"]; return st.PID != 0 && st.PID != first }, "restart")
}

// flaky answers health checks from a fixed list, then always well.
func flaky(answers ...bool) (func(context.Context) error, func() int) {
	var mu sync.Mutex
	n := 0
	return func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			n++
			if n <= len(answers) && !answers[n-1] {
				return errors.New("no answer")
			}
			return nil
		}, func() int {
			mu.Lock()
			defer mu.Unlock()
			return n
		}
}

// A PC that stalls for a moment must not cost the owner a working drive: only
// checks missed in a row restart the worker, and a good answer starts over.
func TestMissedChecksBelowTheLimitKeepTheWorker(t *testing.T) {
	log := &memLog{}
	p := fast()
	p.HealthFailures = 3
	s := New(p, log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	health, calls := flaky(false, false, true, false, false, true)
	go s.Run(ctx, Spec{Name: "w", Command: helper("sleep"), Health: health})
	waitFor(t, 15*time.Second, func() bool { return calls() >= 7 }, "seven checks")
	if log.count("worker-start") != 1 || log.count("worker-unhealthy") != 0 {
		t.Fatalf("worker was restarted: %v", log.ev)
	}
	if log.count("worker-health-missed") != 4 {
		t.Fatalf("missed checks not recorded: %v", log.ev)
	}
}

func TestChecksMissedInARowRestartTheWorker(t *testing.T) {
	log := &memLog{}
	p := fast()
	p.HealthFailures = 3
	s := New(p, log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	health, calls := flaky(false, false, false)
	go s.Run(ctx, Spec{Name: "w", Command: helper("sleep"), Health: health})
	waitFor(t, 10*time.Second, func() bool { return log.count("worker-unhealthy") > 0 }, "unhealthy detection")
	if n := calls(); n != 3 {
		t.Fatalf("killed after %d checks, want 3", n)
	}
	waitFor(t, 10*time.Second, func() bool { return log.count("worker-start") == 2 }, "restart")
}

func TestDefaultPolicyToleratesMissedChecks(t *testing.T) {
	if n := DefaultPolicy().HealthFailures; n != 3 {
		t.Fatalf("HealthFailures = %d, want 3", n)
	}
}

func TestCancelStopsWorkerWithoutRestart(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, Spec{Name: "w", Command: helper("sleep")}); close(done) }()
	waitFor(t, 5*time.Second, func() bool { return s.Status()["w"].PID != 0 }, "start")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if s.Status()["w"].State != Stopped || log.count("worker-start") != 1 {
		t.Fatalf("state %s starts %d", s.Status()["w"].State, log.count("worker-start"))
	}
}

func TestBackoffGrowsWithJitterAndCaps(t *testing.T) {
	p := Policy{InitialBackoff: time.Second, MaxBackoff: 8 * time.Second}
	prev := time.Duration(0)
	for i := 0; i < 10; i++ {
		d := p.backoff(i)
		if d < time.Duration(float64(p.InitialBackoff)*0.8) || d > time.Duration(float64(p.MaxBackoff)*1.2) {
			t.Fatalf("backoff(%d) = %v out of range", i, d)
		}
		if i == 3 && d <= prev/2 {
			t.Fatalf("backoff not growing: %v after %v", d, prev)
		}
		prev = d
	}
}

func TestRequestedRestartDoesNotTripBreaker(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, Spec{Name: "w", Command: helper("restart"), CleanRestartCodes: []int{75}})
	waitFor(t, 10*time.Second, func() bool { return log.count("worker-start") >= 6 }, "several clean restarts")
	if log.count("breaker-open") != 0 || s.Status()["w"].State == Degraded {
		t.Fatalf("requested restarts tripped the breaker: %v", log.ev)
	}
}

// The owner quit Stratus: the worker stays stopped and Run returns.
func TestStopCodeEndsSupervision(t *testing.T) {
	log := &memLog{}
	s := New(fast(), log)
	done := make(chan struct{})
	go func() {
		s.Run(context.Background(), Spec{Name: "w", Command: helper("quit"), CleanRestartCodes: []int{75}, StopCodes: []int{76}})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("supervisor restarted a worker that asked to stay stopped")
	}
	if log.count("worker-start") != 1 || s.Status()["w"].State != Stopped {
		t.Fatalf("after quit: %v %+v", log.ev, s.Status()["w"])
	}
}
