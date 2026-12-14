package health

import "testing"

func TestSummaryPriorities(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want State
	}{
		{"all good", Input{Auth: "connected", Roots: []Item{{Name: "main", State: "running"}}, Pairs: []Item{{Name: "docs", State: "idle"}}}, Connected},
		{"syncing", Input{Auth: "connected", Roots: []Item{{Name: "main", State: "running", Busy: true}}}, Syncing},
		{"no credentials", Input{Auth: "unconfigured"}, Unconfigured},
		{"revoked", Input{Auth: "authorization-required", Pairs: []Item{{Name: "d", State: "attention"}}}, AuthRequired},
		{"deletes held", Input{Auth: "connected", Roots: []Item{{Name: "main", State: "attention"}}}, Attention},
		{"pair needs init", Input{Auth: "connected", Pairs: []Item{{Name: "d", State: "needs-init"}}}, Attention},
		{"refused config", Input{Auth: "connected", Pairs: []Item{{Name: "d", State: "refused"}}}, Attention},
		{"offline", Input{Auth: "offline", Roots: []Item{{Name: "main", State: "running"}}}, Offline},
		{"breaker", Input{Auth: "connected", Roots: []Item{{Name: "main", State: "degraded"}}}, Degraded},
		{"pair failing", Input{Auth: "connected", Pairs: []Item{{Name: "d", State: "failed"}}}, Degraded},
		{"engine restarting", Input{Auth: "connected", Roots: []Item{{Name: "main", State: "backoff"}}}, Recovering},
		{"auth recovering", Input{Auth: "recovering"}, Recovering},
		{"lease busy", Input{Auth: "connected", Pairs: []Item{{Name: "d", State: "lease-busy"}}}, Recovering},
		{"paused", Input{Auth: "connected", Pairs: []Item{{Name: "mirror", State: "idle", Paused: true}}}, Paused},
		{"paused beats syncing", Input{Auth: "connected", Pairs: []Item{{Name: "m", State: "idle", Paused: true}}, Roots: []Item{{Name: "r", State: "running", Busy: true}}}, Paused},
		{"attention beats paused", Input{Auth: "connected", Pairs: []Item{{Name: "m", State: "idle", Paused: true}, {Name: "d", State: "needs-init"}}}, Attention},
		{"low disk space holds a download, not an alarm", Input{Auth: "connected", Pairs: []Item{{Name: "mirror", State: "low-space"}}}, Paused},
		{"attention beats offline", Input{Auth: "offline", Roots: []Item{{Name: "m", State: "attention"}}}, Attention},
	}
	for _, c := range cases {
		s := Summarize(c.in)
		if s.State != c.want {
			t.Errorf("%s: got %s (%v), want %s", c.name, s.State, s.Reasons, c.want)
		}
		if s.State != Connected && s.State != Syncing && len(s.Reasons) == 0 {
			t.Errorf("%s: no reason given for %s", c.name, s.State)
		}
	}
}
