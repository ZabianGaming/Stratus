package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/creds"
	"pcloudsync/internal/logrot"
	"pcloudsync/internal/mount"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
)

func home() string   { return agentpath.Home() }
func suffix() string { return agentpath.Suffix() }

func credStore() (*creds.Store, error) { return creds.Open(filepath.Join(home(), "creds")) }

type settings struct {
	Remote string          `json:"remote"` // rclone remote name holding the pCloud token
	Rclone string          `json:"rclone"` // path to rclone.exe
	Engine string          `json:"engine"` // path to pcs-rclone.exe (CFAPI engine)
	Roots  []ondemand.Root `json:"roots"`  // hybrid/on-demand roots of this device
	Mounts []mount.Mount   `json:"mounts"` // optional cloud-only drives (official rclone + WinFsp)
	Pairs  []pairs.Pair    `json:"pairs"`  // folder pairs and the full mirror (rclone bisync/copy/sync)

	// Cross-device lease (ADR-0008). Unset = pairs that write the cloud refuse to run.
	LeaseRootID *uint64 `json:"lease_root_id,omitempty"` // folder holding /.pcs (0 = account root, needs owner approval)
	LeaseRemote string  `json:"lease_remote,omitempty"`  // remote whose token is used (default: remote)
	LeaseAPIURL string  `json:"lease_api_url,omitempty"` // tests only: API base URL override

	// Syncs that download stop while their drive has less free space than this
	// (ADR-0016). Unset = 20 GB.
	MinFreeGB *float64 `json:"min_free_gb,omitempty"`

	// Cache sizes and the Network Drive's cache folder (ADR-0022).
	Cache cacheSettings `json:"cache,omitempty"`
}

// minFree is the free space a downloading sync keeps on its drive.
func (s settings) minFree() uint64 {
	if s.MinFreeGB != nil && *s.MinFreeGB >= 0 {
		return uint64(*s.MinFreeGB * (1 << 30))
	}
	return 20 << 30
}

func loadSettings() settings {
	s := settings{Remote: "pcs"}
	if b, err := os.ReadFile(filepath.Join(home(), "settings.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.Rclone == "" {
		exe, _ := os.Executable()
		s.Rclone = filepath.Join(filepath.Dir(exe), "rclone.exe")
	}
	if s.Engine == "" {
		exe, _ := os.Executable()
		s.Engine = filepath.Join(filepath.Dir(exe), "pcs-rclone.exe")
	}
	return s
}

// readSettingsFile returns settings.json as it is on disk. A PC that has only
// signed in has no file yet; it starts from just the remote, so the Network
// Drive and the cache settings do not need a sync first. raw is nil then. Any
// other read error is returned: an unreadable file is never replaced.
func readSettingsFile() (raw []byte, cur map[string]any, err error) {
	raw, err = os.ReadFile(filepath.Join(home(), "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, map[string]any{"remote": loadSettings().Remote}, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("settings.json could not be read: %w", err)
	}
	if err := json.Unmarshal(raw, &cur); err != nil {
		return nil, nil, fmt.Errorf("settings.json is unreadable: %w", err)
	}
	if cur == nil { // the file holds "null"
		return nil, nil, errors.New("settings.json is unreadable: it holds no settings")
	}
	return raw, cur, nil
}

// fileLog is an append-only diagnostic log. Nothing secret is ever passed to it.
// It rotates at 10 MB and keeps 3 old files (internal/logrot).
type fileLog struct {
	f *logrot.File
}

func openLog(name string) *fileLog {
	dir := filepath.Join(home(), "logs")
	os.MkdirAll(dir, 0o700)
	return &fileLog{f: &logrot.File{Path: filepath.Join(dir, name)}}
}

func (l *fileLog) Record(kind, subject, detail string) {
	if l == nil || l.f == nil {
		return
	}
	fmt.Fprintf(l.f, "%s %s %s %s\n", time.Now().Format(time.RFC3339), kind, subject, detail)
}

func errorsIs(err error, targets ...error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}
