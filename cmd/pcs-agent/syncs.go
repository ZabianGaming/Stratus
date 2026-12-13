package main

import (
	"encoding/json"
	"fmt"
)

// syncRef names one sync in the Syncs list: a Cloud Files folder ("root") or
// a folder pair / the full mirror ("pair").
type syncRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// syncPause pauses or resumes one sync (ADR-0014).
func syncPause(raw json.RawMessage, rr *rootRunner, pm *pairManager) (any, error) {
	var p struct {
		syncRef
		Paused bool `json:"paused"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	var err error
	switch p.Kind {
	case "root":
		err = rr.setPaused(p.Name, p.Paused)
	case "pair":
		err = pm.setPaused(p.Name, p.Paused)
	default:
		err = fmt.Errorf("unknown sync kind %q", p.Kind)
	}
	if err != nil {
		return nil, err
	}
	return map[string]bool{"paused": p.Paused}, nil
}
