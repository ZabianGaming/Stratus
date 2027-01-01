// Package supervisor keeps long-running workers alive (ADR-0006): restart on
// exit or repeated failed health checks, exponential backoff with jitter, and a circuit
// breaker that marks a crash-looping worker degraded instead of hammering
// pCloud. Workers run inside the agent's kill-on-close Job Object (jobobj), so
// they never outlive the agent.
package supervisor

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os/exec"
	"slices"
	"sync"
	"time"
)

type State string

const (
	Running  State = "running"
	Backoff  State = "backoff"
	Degraded State = "degraded"
	Stopped  State = "stopped"
)

type Policy struct {
	InitialBackoff, MaxBackoff time.Duration
	StableAfter                time.Duration // a run this long resets the backoff
	BreakerFailures            int           // failures within BreakerWindow that trip the breaker
	BreakerWindow, Cooldown    time.Duration
	HealthEvery, HealthTimeout time.Duration
	HealthFailures             int // checks missed in a row that restart the worker (at least 1)
}

// DefaultPolicy: first restart after ~1 s (recovery well under 15 s), at most
// 5 failures per hour before a 15-minute degraded cooldown. Three checks missed
// in a row restart a hung worker, after about 1.5 minutes: a PC that stalls for
// a moment must not interrupt files open on the drive.
func DefaultPolicy() Policy {
	return Policy{InitialBackoff: time.Second, MaxBackoff: 5 * time.Minute, StableAfter: 10 * time.Minute,
		BreakerFailures: 5, BreakerWindow: time.Hour, Cooldown: 15 * time.Minute,
		HealthEvery: 30 * time.Second, HealthTimeout: 20 * time.Second, HealthFailures: 3}
}

func (p Policy) backoff(attempt int) time.Duration {
	d := p.InitialBackoff
	for i := 0; i < attempt && d < p.MaxBackoff; i++ {
		d *= 2
	}
	if d > p.MaxBackoff {
		d = p.MaxBackoff
	}
	return time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
}

type Spec struct {
	Name    string
	Command func(context.Context) *exec.Cmd
	Health  func(context.Context) error // optional progress check
	// CleanRestartCodes are exit codes meaning "restart me now" (e.g. after a
	// settings change). They restart immediately and never count as failures.
	CleanRestartCodes []int
	// StopCodes are exit codes meaning "stay stopped" (the owner quit
	// Stratus): Run returns instead of restarting the worker.
	StopCodes []int
}

type Status struct {
	State    State
	PID      int
	Restarts int
	LastExit string
}

// Recorder receives the recovery log (journal adapter in production).
type Recorder interface {
	Record(kind, subject, detail string)
}

type Supervisor struct {
	p   Policy
	log Recorder
	mu  sync.Mutex
	st  map[string]Status
}

func New(p Policy, log Recorder) *Supervisor {
	return &Supervisor{p: p, log: log, st: map[string]Status{}}
}

func (s *Supervisor) Status() map[string]Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Status, len(s.st))
	for k, v := range s.st {
		out[k] = v
	}
	return out
}

func (s *Supervisor) set(name string, f func(*Status)) {
	s.mu.Lock()
	st := s.st[name]
	f(&st)
	s.st[name] = st
	s.mu.Unlock()
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Run supervises one worker until ctx is cancelled. One process per spec at a
// time: a new process is started only after the previous one has exited.
func (s *Supervisor) Run(ctx context.Context, spec Spec) {
	var failures []time.Time
	attempt, starts := 0, 0
	defer s.set(spec.Name, func(st *Status) { st.State, st.PID = Stopped, 0 })
	for ctx.Err() == nil {
		started := time.Now()
		reason, code, err := s.runOnce(ctx, spec, starts)
		starts++
		if ctx.Err() != nil {
			return
		}
		if slices.Contains(spec.StopCodes, code) {
			s.log.Record("worker-stop-requested", spec.Name, reason)
			s.set(spec.Name, func(st *Status) { st.PID, st.LastExit = 0, reason })
			return
		}
		if slices.Contains(spec.CleanRestartCodes, code) {
			s.log.Record("worker-restart-requested", spec.Name, reason)
			s.set(spec.Name, func(st *Status) { st.PID, st.LastExit = 0, reason })
			if !sleep(ctx, 200*time.Millisecond) {
				return
			}
			continue
		}
		s.log.Record("worker-exit", spec.Name, reason)
		s.set(spec.Name, func(st *Status) { st.PID, st.LastExit = 0, reason })
		if err != nil {
			s.log.Record("worker-start-failed", spec.Name, err.Error())
		}
		if time.Since(started) >= s.p.StableAfter {
			attempt = 0
		}
		now := time.Now()
		failures = append(failures, now)
		for len(failures) > 0 && now.Sub(failures[0]) > s.p.BreakerWindow {
			failures = failures[1:]
		}
		if len(failures) >= s.p.BreakerFailures {
			s.log.Record("breaker-open", spec.Name, fmt.Sprintf("%d failures in %v", len(failures), s.p.BreakerWindow))
			s.set(spec.Name, func(st *Status) { st.State = Degraded })
			if !sleep(ctx, s.p.Cooldown) {
				return
			}
			failures, attempt = nil, 0
			s.log.Record("breaker-half-open", spec.Name, "")
			continue
		}
		s.set(spec.Name, func(st *Status) { st.State = Backoff })
		if !sleep(ctx, s.p.backoff(attempt)) {
			return
		}
		attempt++
	}
}

func (s *Supervisor) runOnce(ctx context.Context, spec Spec, starts int) (string, int, error) {
	wctx, kill := context.WithCancel(ctx)
	defer kill()
	cmd := spec.Command(wctx)
	if err := cmd.Start(); err != nil {
		return "start failed", -1, err
	}
	s.log.Record("worker-start", spec.Name, fmt.Sprint(cmd.Process.Pid))
	s.set(spec.Name, func(st *Status) {
		st.State, st.PID = Running, cmd.Process.Pid
		if starts > 0 {
			st.Restarts++
		}
	})
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var tick <-chan time.Time
	if spec.Health != nil && s.p.HealthEvery > 0 {
		t := time.NewTicker(s.p.HealthEvery)
		defer t.Stop()
		tick = t.C
	}
	missed := 0
	for {
		select {
		case err := <-done:
			code := -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
			if err != nil {
				return err.Error(), code, nil
			}
			return "exited", code, nil
		case <-tick:
			hctx, cancel := context.WithTimeout(ctx, s.p.HealthTimeout)
			herr := spec.Health(hctx)
			cancel()
			if herr == nil {
				missed = 0
				continue
			}
			if ctx.Err() != nil {
				continue
			}
			missed++
			if missed < s.p.HealthFailures {
				s.log.Record("worker-health-missed", spec.Name, fmt.Sprintf("%d of %d: %v", missed, s.p.HealthFailures, herr))
				continue
			}
			s.log.Record("worker-unhealthy", spec.Name, herr.Error())
			kill()
			<-done
			return "killed: unhealthy: " + herr.Error(), -1, nil
		}
	}
}
