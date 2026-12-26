// Package agentpath is the single definition of where the agent lives and how
// its named pipe and mutexes are named, shared by pcs-agent and pcs-tray.
// PCS_HOME overrides the home for tests and gives that instance its own
// pipe and mutex names.
package agentpath

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"

	"pcloudsync/internal/ipc"
)

// Home is the agent's folder: %LOCALAPPDATA%\Stratus\agent, or the old
// PcloudSync\agent while its data has not moved yet (see MoveData).
func Home() string {
	if h := os.Getenv("PCS_HOME"); h != "" {
		return h
	}
	return homeIn(os.Getenv("LOCALAPPDATA"))
}

func Suffix() string {
	h := os.Getenv("PCS_HOME")
	if h == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToLower(h)))
	return "-" + hex.EncodeToString(sum[:4])
}

// Pipe is the agent's IPC pipe for the current user (and test home).
func Pipe() (string, error) {
	p, err := ipc.AgentPipeName()
	if err != nil {
		return "", err
	}
	return p + Suffix(), nil
}

// RecordRunning notes, in the home, the program now holding the lock for kind
// ("keeper" or "tray"): Stratus.exe uses it to tell whether the Stratus already
// running on this data is the same copy as itself (an installed version, or a
// development build in another folder). Called right after taking the lock, so
// the file always names the current holder. Best effort.
func RecordRunning(kind string) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	h := Home()
	if os.MkdirAll(h, 0o700) != nil {
		return
	}
	os.WriteFile(filepath.Join(h, "running-"+kind+".txt"), []byte(exe), 0o600)
}

// Running returns the program recorded by RecordRunning for kind, or "".
func Running(kind string) string {
	b, err := os.ReadFile(filepath.Join(Home(), "running-"+kind+".txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
