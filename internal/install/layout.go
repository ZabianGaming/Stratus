// Package install is the Stratus installer, updater and uninstaller
// (ADR-0013). Setup (cmd/stratus-setup) and the installed launcher
// (Stratus.exe) share it, so a fresh install and an update run the same steps.
//
// Layout (per user, no elevation):
//
//	<root>\Stratus.exe        stable launcher; tasks and shortcuts point here
//	<root>\current            active version
//	<root>\previous           version to roll back to
//	<root>\versions\<v>\      binaries + files.json (per-file SHA-256)
//
// User data (%LOCALAPPDATA%\Stratus) is never touched.
package install

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pcloudsync/internal/release"
	"pcloudsync/internal/winfs"
)

const (
	Product      = "Stratus"
	LauncherName = "Stratus.exe"
	FilesName    = "files.json"
)

// DefaultRoot is %LOCALAPPDATA%\Programs\Stratus (STRATUS_ROOT overrides, for tests).
func DefaultRoot() string {
	if r := os.Getenv("STRATUS_ROOT"); r != "" {
		return r
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", Product)
}

type Layout struct{ Root string }

func (l Layout) Launcher() string           { return filepath.Join(l.Root, LauncherName) }
func (l Layout) VersionDir(v string) string { return filepath.Join(l.Root, "versions", v) }

func (l Layout) read(name string) string {
	b, err := os.ReadFile(filepath.Join(l.Root, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Current is the active version ("" when not installed).
func (l Layout) Current() string  { return l.read("current") }
func (l Layout) Previous() string { return l.read("previous") }

func (l Layout) write(name, v string) error {
	return winfs.WriteFileAtomic(filepath.Join(l.Root, name), []byte(v+"\r\n"))
}

// Installed reports whether root holds an installation with a valid active version.
func (l Layout) Installed() bool {
	v := l.Current()
	if v == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(l.VersionDir(v), "pcs-agent.exe"))
	return err == nil
}

// HasOlderThan reports whether the active version or the one to roll back to
// is older than v.
func (l Layout) HasOlderThan(v string) bool {
	for _, x := range []string{l.Current(), l.Previous()} {
		if x != "" && release.Newer(v, x) {
			return true
		}
	}
	return false
}

// Binaries returns the agent and tray of the active version.
func (l Layout) Binaries() (agent, tray string, err error) {
	v := l.Current()
	if v == "" {
		return "", "", errors.New("Stratus is not installed here (no active version)")
	}
	d := l.VersionDir(v)
	return filepath.Join(d, "pcs-agent.exe"), filepath.Join(d, "pcs-tray.exe"), nil
}

// Files is files.json: what a version folder must contain.
type Files struct {
	Version string            `json:"version"`
	Files   map[string]string `json:"files"` // name -> SHA-256 hex
	Deps    map[string]string `json:"deps,omitempty"`
}

// ReadFiles loads files.json from a version folder.
func ReadFiles(dir string) (*Files, error) {
	b, err := os.ReadFile(filepath.Join(dir, FilesName))
	if err != nil {
		return nil, err
	}
	var f Files
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", FilesName, err)
	}
	return &f, nil
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ErrDamaged means a version folder does not match its files.json.
var ErrDamaged = errors.New("installation damaged")

// Verify checks every file listed in files.json against its hash.
func (f *Files) Verify(dir string) error {
	if len(f.Files) == 0 {
		return fmt.Errorf("%w: %s lists no files", ErrDamaged, FilesName)
	}
	for name, want := range f.Files {
		if name != filepath.Base(name) {
			return fmt.Errorf("%w: bad file name %q", ErrDamaged, name)
		}
		got, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("%w: %s: %v", ErrDamaged, name, err)
		}
		if !strings.EqualFold(got, want) {
			return fmt.Errorf("%w: %s does not match the release", ErrDamaged, name)
		}
	}
	return nil
}

// VerifyRunning checks the version folder holding exe, when exe runs from an
// installation. Development builds (no files.json next to them) return nil.
func VerifyRunning(exe string) error {
	dir := filepath.Dir(exe)
	f, err := ReadFiles(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDamaged, err)
	}
	return f.Verify(dir)
}
