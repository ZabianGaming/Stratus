package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// After an update installed from the app, the new tray opens the dashboard on
// Support, where the page presses "Check now" so the owner sees the new version
// confirmed. Setup writes update-result.json once its health check passes,
// which is usually after this tray has started, so the tray keeps looking for
// a while. A marker file makes sure each update is shown once, even if the
// tray restarts.

const (
	updatedTab     = "updated" // the page shows Support and checks for updates
	justUpdatedFor = 15 * time.Minute
)

type updateResult struct {
	Time       time.Time `json:"time"`
	Version    string    `json:"version"`
	OK         bool      `json:"ok"`
	RolledBack bool      `json:"rolled_back"`
	InApp      bool      `json:"in_app"`
}

// justUpdated reports the version of an in-app update that finished
// successfully since (shortly before) start and has not been shown yet, and
// marks it shown.
func justUpdated(home string, start, now time.Time) (string, bool) {
	b, err := os.ReadFile(filepath.Join(home, "update-result.json"))
	if err != nil {
		return "", false
	}
	var r updateResult
	if json.Unmarshal(b, &r) != nil || !r.OK || r.RolledBack || !r.InApp || r.Time.IsZero() {
		return "", false
	}
	// Setup starts this tray during the install, before it writes the result.
	if r.Time.Before(start.Add(-justUpdatedFor)) || now.Sub(r.Time) > justUpdatedFor {
		return "", false
	}
	marker := filepath.Join(home, "update-shown")
	stamp := r.Time.UTC().Format(time.RFC3339Nano)
	if old, _ := os.ReadFile(marker); string(old) == stamp {
		return "", false
	}
	if os.WriteFile(marker, []byte(stamp), 0o600) != nil {
		return "", false // never reopen the dashboard in a loop
	}
	return r.Version, true
}
