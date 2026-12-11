// Package auth is the connection/authorization state machine (ADR-0005).
//
// It never clears credentials. The only way to reach AuthRequired is three
// confirmed authorization failures from independent probes spread over at
// least ten minutes, with no success in between; network, server and unknown
// errors never count. Because pCloud answers a wrong-region token with the same
// 2094 as a revoked one, the other region is probed once per episode first.
// Probes that may carry a bad token are rate-limited (5 min doubling to 1 h),
// since repeated invalid-token traffic triggers pCloud IP blocks.
package auth

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Class int

const (
	OK Class = iota
	Network
	Server
	AuthSuspect
	Unknown
)

func (c Class) String() string {
	return [...]string{"ok", "network", "server", "auth-suspect", "unknown"}[c]
}

type Result struct {
	Class Class
	Code  int
}

type State string

const (
	Connected    State = "connected"
	Offline      State = "offline"
	Degraded     State = "degraded"
	Recovering   State = "recovering"
	AuthRequired State = "authorization-required"
	LoggedOut    State = "logged-out"
)

var (
	pcloudCode = regexp.MustCompile(`pcloud error: .*\((\d+)\)`)
	httpCode   = regexp.MustCompile(`HTTP error (\d{3})`)
	authCodes  = map[int]bool{1000: true, 2000: true, 2094: true, 2095: true}
	netMarkers = []string{"no such host", "dial tcp", "connectex", "tls handshake", "i/o timeout",
		"connection reset", "forcibly closed", "wsarecv", "wsasend", "network is unreachable",
		"context deadline exceeded", "unexpected eof", "connection refused"}
)

// Classify maps rclone/pCloud error output to a Result. failed is false when
// the probe command succeeded.
func Classify(output string, failed bool) Result {
	if !failed {
		return Result{Class: OK}
	}
	if m := pcloudCode.FindStringSubmatch(output); m != nil {
		code, _ := strconv.Atoi(m[1])
		switch {
		case authCodes[code]:
			return Result{AuthSuspect, code}
		case code/1000 == 4 || code/1000 == 5:
			return Result{Server, code}
		}
		return Result{Unknown, code}
	}
	if m := httpCode.FindStringSubmatch(output); m != nil {
		code, _ := strconv.Atoi(m[1])
		switch {
		case code == 401 || code == 403:
			return Result{AuthSuspect, code}
		case code == 429 || code >= 500:
			return Result{Server, code}
		}
		return Result{Unknown, code}
	}
	low := strings.ToLower(output)
	for _, n := range netMarkers {
		if strings.Contains(low, n) {
			return Result{Class: Network}
		}
	}
	return Result{Class: Unknown}
}

const (
	healthyInterval = 30 * time.Minute
	authGapMin      = 5 * time.Minute
	authGapMax      = time.Hour
	confirmCount    = 3
	confirmSpan     = 10 * time.Minute
	hintDebounce    = 15 * time.Second
)

// Machine is not safe for concurrent use; the agent drives it from one goroutine.
type Machine struct {
	home, other  string
	state        State
	next         time.Time
	authFails    int
	firstFail    time.Time
	authGap      time.Duration
	transient    time.Duration
	pendingOther bool
	otherTried   bool
	mismatch     string
}

// New starts in Recovering with an immediate probe against home.
func New(home string, now time.Time) *Machine {
	other := "eapi.pcloud.com"
	if home == other {
		other = "api.pcloud.com"
	}
	return &Machine{home: home, other: other, state: Recovering, next: now, authGap: authGapMin}
}

func (m *Machine) State() State { return m.state }

// RegionMismatch returns the other region's host if a probe there succeeded
// while home failed with 2094. The agent then rewrites the config hostname.
func (m *Machine) RegionMismatch() string { return m.mismatch }

// Next returns when and against which host to probe. Zero time: never.
func (m *Machine) Next(now time.Time) (time.Time, string) {
	if m.state == LoggedOut {
		return time.Time{}, ""
	}
	if m.pendingOther {
		return m.next, m.other
	}
	return m.next, m.home
}

func (m *Machine) inEpisode() bool { return m.authFails > 0 }

func (m *Machine) transientNext(now time.Time, min, max time.Duration) time.Time {
	switch {
	case m.transient < min:
		m.transient = min
	case m.transient < max:
		m.transient *= 2
		if m.transient > max {
			m.transient = max
		}
	}
	at := now.Add(m.transient)
	if m.inEpisode() {
		// Every probe carries the token: keep auth spacing during an episode.
		if earliest := now.Add(m.authGap); earliest.After(at) {
			at = earliest
		}
	}
	return at
}

// Apply records a probe result obtained against host at time now.
func (m *Machine) Apply(r Result, host string, now time.Time) {
	switch r.Class {
	case OK:
		if host != m.home {
			m.mismatch = host
		}
		m.state, m.authFails, m.authGap, m.transient = Connected, 0, authGapMin, 0
		m.pendingOther, m.otherTried = false, false
		m.next = now.Add(healthyInterval)
	case Network:
		if m.state != AuthRequired {
			m.state = Offline
		}
		m.next = m.transientNext(now, 30*time.Second, 5*time.Minute)
	case Server, Unknown:
		if m.state != AuthRequired {
			m.state = Degraded
		}
		m.next = m.transientNext(now, time.Minute, 15*time.Minute)
	case AuthSuspect:
		if host == m.other {
			m.pendingOther, m.otherTried = false, true
		} else {
			if m.authFails == 0 {
				m.firstFail = now
			}
			m.authFails++
			if r.Code == 2094 && !m.otherTried {
				m.pendingOther = true
			}
		}
		if m.authFails >= confirmCount && now.Sub(m.firstFail) >= confirmSpan {
			m.state = AuthRequired
		} else if m.state != AuthRequired {
			m.state = Recovering
		}
		m.next = now.Add(m.authGap)
		if m.authGap *= 2; m.authGap > authGapMax {
			m.authGap = authGapMax
		}
	}
}

// Hint is a failure reported by a worker. It may bring the next probe
// forward but never changes state or counts toward confirmation.
func (m *Machine) Hint(r Result, now time.Time) {
	if r.Class == OK || m.state == LoggedOut {
		return
	}
	at := now.Add(hintDebounce)
	if m.inEpisode() {
		return // already probing on the auth schedule
	}
	if at.Before(m.next) {
		m.next = at
	}
}

// Logout is explicit and terminal; credentials are deleted by the caller.
func (m *Machine) Logout() { m.state, m.next = LoggedOut, time.Time{} }
