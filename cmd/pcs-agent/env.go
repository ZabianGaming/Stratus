package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/creds"
	"pcloudsync/internal/mount"
	"pcloudsync/internal/ondemand"
	"pcloudsync/internal/pairs"
)

// home is %LOCALAPPDATA%\PcloudSync\agent. PCS_HOME overrides it for tests
// and gives that instance its own pipe and mutex names.
func home() string {
	if h := os.Getenv("PCS_HOME"); h != "" {
		return h
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "agent")
}

func suffix() string {
	h := os.Getenv("PCS_HOME")
	if h == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(h)))
	return "-" + hex.EncodeToString(sum[:4])
}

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

// fileLog is an append-only diagnostic log. Nothing secret is ever passed to it.
type fileLog struct {
	mu sync.Mutex
	f  *os.File
}

func openLog(name string) *fileLog {
	dir := filepath.Join(home(), "logs")
	os.MkdirAll(dir, 0o700)
	p := filepath.Join(dir, name)
	if fi, err := os.Stat(p); err == nil && fi.Size() > 2<<20 {
		os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return &fileLog{}
	}
	return &fileLog{f: f}
}

func (l *fileLog) Record(kind, subject, detail string) {
	if l.f == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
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
