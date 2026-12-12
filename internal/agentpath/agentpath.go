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

func Home() string {
	if h := os.Getenv("PCS_HOME"); h != "" {
		return h
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "PcloudSync", "agent")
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
