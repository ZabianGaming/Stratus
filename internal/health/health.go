// Package health condenses agent, auth, root, mount and pair states into the
// one state the tray shows (Phase 4), with human-readable reasons. The most
// actionable state wins: something the owner must do beats a transient problem.
package health

import "fmt"

type State string

const (
	Unconfigured State = "unconfigured"           // no pCloud login yet
	AuthRequired State = "authorization-required" // pCloud login must be renewed
	Attention    State = "attention"              // the owner must review something
	Offline      State = "offline"                // no network; local files still work
	Degraded     State = "degraded"               // something keeps failing; retrying slowly
	Recovering   State = "recovering"             // restarting or retrying
	Paused       State = "paused"                 // the owner paused a sync (ADR-0014)
	Syncing      State = "syncing"
	Connected    State = "connected"
)

type Item struct {
	Name   string
	Kind   string // root, mount, pair
	State  string
	Busy   bool
	Paused bool
}

type Input struct {
	Auth   string
	Roots  []Item
	Mounts []Item
	Pairs  []Item
}

type Summary struct {
	State   State    `json:"state"`
	Reasons []string `json:"reasons,omitempty"`
}

var rank = map[State]int{Unconfigured: 0, AuthRequired: 1, Attention: 2, Offline: 3, Degraded: 4, Recovering: 5, Paused: 6, Syncing: 7, Connected: 8}

func classify(kind, s string) (State, string) {
	switch s {
	case "attention", "deletes-held":
		return Attention, "deletions are waiting for your review"
	case "needs-init":
		return Attention, "first sync needs your review"
	case "low-space":
		return Paused, "the drive is low on space; syncing resumes by itself when there is room"
	case "refused":
		return Attention, "configuration was refused (see details)"
	case "root-missing":
		return Attention, "folder is missing or was emptied; nothing was changed"
	case "degraded", "failed":
		return Degraded, "keeps failing; retrying with backoff"
	case "backoff", "starting", "recovering", "lease-busy", "lease-lost":
		return Recovering, "restarting or waiting to retry"
	}
	return Connected, ""
}

func Summarize(in Input) Summary {
	best, reasons := Connected, []string{}
	consider := func(s State, why string) {
		switch {
		case rank[s] < rank[best]:
			best, reasons = s, []string{why}
		case s == best && why != "" && s != Connected && s != Syncing:
			reasons = append(reasons, why)
		}
	}
	switch in.Auth {
	case "unconfigured":
		consider(Unconfigured, "Sign in to pCloud to start syncing")
	case "authorization-required":
		consider(AuthRequired, "pCloud rejected the stored login; sign in again (nothing was deleted)")
	case "offline":
		consider(Offline, "pCloud is unreachable; files on this PC keep working")
	case "degraded":
		consider(Degraded, "pCloud is answering with errors; retrying")
	case "recovering":
		consider(Recovering, "Checking the pCloud connection")
	case "credential-error":
		consider(Attention, "The stored login could not be read")
	}
	busy := false
	for _, group := range [][]Item{in.Roots, in.Mounts, in.Pairs} {
		for _, it := range group {
			s, why := classify(it.Kind, it.State)
			if s == Connected && it.Paused {
				s, why = Paused, "paused"
			}
			if s != Connected {
				consider(s, fmt.Sprintf("%s %q: %s", kindName(it.Kind), it.Name, why))
			}
			busy = busy || it.Busy || it.State == "running" && it.Kind == "pair"
		}
	}
	if best == Connected && busy {
		best = Syncing
	}
	if best == Connected || best == Syncing {
		reasons = nil
	}
	return Summary{State: best, Reasons: reasons}
}

func kindName(k string) string {
	switch k {
	case "pair":
		return "Folder pair"
	case "mount":
		return "Network drive"
	}
	return "Sync root"
}
