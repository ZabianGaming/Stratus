package auth

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

const us, eu = "api.pcloud.com", "eapi.pcloud.com"

func TestClassify(t *testing.T) {
	cases := []struct {
		out  string
		want Class
		code int
	}{
		{"", OK, 0},
		{"Failed to lsjson: pcloud error: Invalid 'access_token' provided. (2094)", AuthSuspect, 2094},
		{"pcloud error: Log in required. (1000)", AuthSuspect, 1000},
		{"pcloud error: Log in failed. (2000)", AuthSuspect, 2000},
		{"pcloud error: Too many login tries from this IP address. (4000)", Server, 4000},
		{"pcloud error: Internal error. Try again later. (5000)", Server, 5000},
		{"dial tcp: lookup api.pcloud.com: no such host", Network, 0},
		{"Get \"https://api.pcloud.com/listfolder\": dial tcp 1.2.3.4:443: connectex: No connection could be made", Network, 0},
		{"net/http: TLS handshake timeout", Network, 0},
		{"read tcp 10.0.0.2:5000->1.2.3.4:443: wsarecv: An existing connection was forcibly closed", Network, 0},
		{"HTTP error 401 (401 Unauthorized) returned body", AuthSuspect, 401},
		{"HTTP error 503 (503 Service Unavailable)", Server, 503},
		{"something entirely unexpected", Unknown, 0},
	}
	for _, c := range cases {
		r := Classify(c.out, c.out != "")
		if r.Class != c.want || r.Code != c.code {
			t.Errorf("Classify(%q) = %v/%d, want %v/%d", c.out, r.Class, r.Code, c.want, c.code)
		}
	}
}

// driver replays probe results through the machine at the times it asks for.
type driver struct {
	m   *Machine
	now time.Time
}

func (d *driver) probe(r Result) (State, string) {
	at, host := d.m.Next(d.now)
	if at.After(d.now) {
		d.now = at
	}
	d.m.Apply(r, host, d.now)
	return d.m.State(), host
}

func newDriver() *driver { return &driver{m: New(us, t0), now: t0} }

func TestTransientFailuresNeverRequireAuthorization(t *testing.T) {
	d := newDriver()
	for i := 0; i < 200; i++ {
		for _, r := range []Result{{Class: Network}, {Class: Server, Code: 5000}, {Class: Server, Code: 4000}, {Class: Unknown}} {
			if s, _ := d.probe(r); s == AuthRequired || s == LoggedOut {
				t.Fatalf("transient failure %v moved to %s", r, s)
			}
		}
	}
}

func TestStateLabels(t *testing.T) {
	d := newDriver()
	if s, _ := d.probe(Result{Class: Network}); s != Offline {
		t.Fatalf("network -> %s", s)
	}
	if s, _ := d.probe(Result{Class: Server, Code: 5000}); s != Degraded {
		t.Fatalf("server -> %s", s)
	}
	if s, _ := d.probe(Result{Class: OK}); s != Connected {
		t.Fatalf("ok -> %s", s)
	}
	if s, _ := d.probe(Result{Class: AuthSuspect, Code: 1000}); s != Recovering {
		t.Fatalf("auth suspect -> %s", s)
	}
}

func TestConfirmedRevocationRequiresThreeFailuresOverTenMinutes(t *testing.T) {
	d := newDriver()
	start := d.now
	var s State
	for i := 0; i < 3; i++ {
		s, _ = d.probe(Result{Class: AuthSuspect, Code: 1000})
	}
	if d.now.Sub(start) < 10*time.Minute {
		t.Fatalf("three auth probes within %v: spacing too short", d.now.Sub(start))
	}
	if s != AuthRequired {
		t.Fatalf("after 3 spaced auth failures: %s", s)
	}
}

func TestSuccessResetsAuthFailureCount(t *testing.T) {
	d := newDriver()
	d.probe(Result{Class: AuthSuspect, Code: 1000})
	d.probe(Result{Class: AuthSuspect, Code: 1000})
	d.probe(Result{Class: OK})
	s, _ := d.probe(Result{Class: AuthSuspect, Code: 1000})
	if s != Recovering {
		t.Fatalf("count not reset by success: %s", s)
	}
}

func TestAuthProbesAreRateLimited(t *testing.T) {
	d := newDriver()
	d.probe(Result{Class: AuthSuspect, Code: 2000})
	last := d.now
	for i := 0; i < 6; i++ {
		d.probe(Result{Class: AuthSuspect, Code: 2000})
		if gap := d.now.Sub(last); gap < 5*time.Minute || gap > time.Hour {
			t.Fatalf("auth probe gap %v outside [5m, 1h]", gap)
		}
		last = d.now
	}
}

func Test2094ProbesOtherRegionOnceBeforeGivingUp(t *testing.T) {
	d := newDriver()
	_, h1 := d.probe(Result{Class: AuthSuspect, Code: 2094})
	_, h2 := d.probe(Result{Class: AuthSuspect, Code: 2094})
	_, h3 := d.probe(Result{Class: AuthSuspect, Code: 2094})
	if h1 != us || h2 != eu || h3 != us {
		t.Fatalf("hosts probed %s, %s, %s; want us, eu, us", h1, h2, h3)
	}
}

func TestOtherRegionSuccessReportsRegionMismatch(t *testing.T) {
	d := newDriver()
	d.probe(Result{Class: AuthSuspect, Code: 2094})
	s, host := d.probe(Result{Class: OK})
	if host != eu || s != Connected || d.m.RegionMismatch() != eu {
		t.Fatalf("state %s host %s mismatch %q", s, host, d.m.RegionMismatch())
	}
}

func TestAuthRequiredKeepsProbingAndSelfHeals(t *testing.T) {
	d := newDriver()
	for d.m.State() != AuthRequired {
		d.probe(Result{Class: AuthSuspect, Code: 1000})
	}
	before := d.now
	at, _ := d.m.Next(d.now)
	if at.Sub(before) > time.Hour {
		t.Fatal("no further probe within an hour")
	}
	if s, _ := d.probe(Result{Class: OK}); s != Connected {
		t.Fatalf("did not self-heal: %s", s)
	}
}

func TestHintsSchedulePromptProbeButAreNotCounted(t *testing.T) {
	d := newDriver()
	d.probe(Result{Class: OK})
	for i := 0; i < 10; i++ {
		d.m.Hint(Result{Class: AuthSuspect, Code: 1000}, d.now)
	}
	if d.m.State() != Connected {
		t.Fatalf("hints changed state to %s", d.m.State())
	}
	at, _ := d.m.Next(d.now)
	if at.Sub(d.now) > time.Minute {
		t.Fatalf("hint did not schedule a prompt probe: in %v", at.Sub(d.now))
	}
}

func TestLogoutIsTerminalUntilReconfigured(t *testing.T) {
	d := newDriver()
	d.m.Logout()
	if d.m.State() != LoggedOut {
		t.Fatal("not logged out")
	}
	if at, _ := d.m.Next(d.now); !at.IsZero() {
		t.Fatal("logged-out machine still schedules probes")
	}
}
