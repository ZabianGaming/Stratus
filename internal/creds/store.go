// Package creds is the agent's credential custody (ADR-0005). The pCloud token
// lives only in an rclone config encrypted with rclone's own format. The
// config password is 32 random bytes, protected with DPAPI (CurrentUser), and
// handed to rclone through --password-command. The agent is the only writer.
//
// Failure behavior: nothing here deletes credentials except Logout. A corrupt
// config is preserved as *.corrupt and replaced from the newest good backup.
// If no copy decrypts, Load fails closed and modifies nothing.
package creds

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"pcloudsync/internal/dpapi"
	"pcloudsync/internal/rcloneconf"
	"pcloudsync/internal/winfs"
)

const (
	keyFile    = "config.key"
	configFile = "rclone.conf"
	backups    = 2
)

var (
	ErrAlreadyInitialized  = errors.New("creds: already initialized")
	ErrNotConfigured       = errors.New("creds: not configured")
	ErrUnreadable          = errors.New("creds: no readable config copy")
	ErrRecoveredFromBackup = errors.New("creds: config was corrupt and was restored from a backup")
)

// Store is a credential directory with a user-only DACL.
type Store struct{ dir string }

// Open creates (or tightens) the private directory and returns the store.
func Open(dir string) (*Store, error) {
	if err := winfs.MkdirPrivate(dir); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) Dir() string        { return s.dir }
func (s *Store) ConfigPath() string { return filepath.Join(s.dir, configFile) }
func (s *Store) backup(i int) string {
	return fmt.Sprintf("%s.bak%d", s.ConfigPath(), i)
}

// Init creates the DPAPI-protected config password. It never replaces one.
func (s *Store) Init() error {
	p := filepath.Join(s.dir, keyFile)
	if _, err := os.Stat(p); err == nil {
		return ErrAlreadyInitialized
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	blob, err := dpapi.Protect([]byte(base64.RawURLEncoding.EncodeToString(raw)))
	if err != nil {
		return err
	}
	return winfs.WriteFileAtomic(p, blob)
}

// Password returns the rclone config password. Callers must never log it.
func (s *Store) Password() (string, error) {
	blob, err := os.ReadFile(filepath.Join(s.dir, keyFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotConfigured
	}
	if err != nil {
		return "", err
	}
	pw, err := dpapi.Unprotect(blob)
	if err != nil {
		return "", fmt.Errorf("creds: key not usable by this user/machine: %w", err)
	}
	return string(pw), nil
}

func (s *Store) readable(path, pw string) ([]byte, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	plain, err := rcloneconf.Decrypt(b, pw)
	return plain, err == nil
}

// Load returns the decrypted config. ErrRecoveredFromBackup is returned with
// valid data when the main copy was corrupt and has been restored.
func (s *Store) Load() ([]byte, error) {
	pw, err := s.Password()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(s.ConfigPath()); errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotConfigured
	}
	if plain, ok := s.readable(s.ConfigPath(), pw); ok {
		return plain, nil
	}
	for i := 1; i <= backups; i++ {
		plain, ok := s.readable(s.backup(i), pw)
		if !ok {
			continue
		}
		bad, _ := os.ReadFile(s.ConfigPath())
		if err := winfs.WriteFileAtomic(s.ConfigPath()+".corrupt", bad); err != nil {
			return nil, err
		}
		good, _ := os.ReadFile(s.backup(i))
		if err := winfs.WriteFileAtomic(s.ConfigPath(), good); err != nil {
			return nil, err
		}
		return plain, ErrRecoveredFromBackup
	}
	return nil, ErrUnreadable
}

// Save validates, encrypts and atomically writes plain, keeping the last two
// readable copies as backups, then verifies the written file decrypts.
func (s *Store) Save(plain []byte) error {
	if _, err := rcloneconf.Parse(plain); err != nil {
		return err
	}
	pw, err := s.Password()
	if err != nil {
		return err
	}
	enc, err := rcloneconf.Encrypt(plain, pw)
	if err != nil {
		return err
	}
	if cur, ok := s.readable(s.ConfigPath(), pw); ok && cur != nil {
		for i := backups; i > 1; i-- {
			if b, err := os.ReadFile(s.backup(i - 1)); err == nil {
				if err := winfs.WriteFileAtomic(s.backup(i), b); err != nil {
					return err
				}
			}
		}
		b, _ := os.ReadFile(s.ConfigPath())
		if err := winfs.WriteFileAtomic(s.backup(1), b); err != nil {
			return err
		}
	}
	if err := winfs.WriteFileAtomic(s.ConfigPath(), enc); err != nil {
		return err
	}
	if got, ok := s.readable(s.ConfigPath(), pw); !ok || string(got) != string(plain) {
		return errors.New("creds: verification after write failed")
	}
	return nil
}

// Import encrypts a plaintext rclone config into the store. The source file is
// left in place; removing it is the owner's decision.
func (s *Store) Import(src string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if rcloneconf.IsEncrypted(b) {
		return errors.New("creds: import expects a plaintext rclone config")
	}
	return s.Save(b)
}

// Remote returns one section of the decrypted config.
func (s *Store) Remote(name string) (map[string]string, error) {
	plain, err := s.Load()
	if err != nil && !errors.Is(err, ErrRecoveredFromBackup) {
		return nil, err
	}
	secs, err := rcloneconf.Parse(plain)
	if err != nil {
		return nil, err
	}
	r, ok := secs[name]
	if !ok {
		return nil, fmt.Errorf("creds: remote %q not configured", name)
	}
	return r, nil
}

// Logout deletes every credential file. It is only ever called on an explicit
// user request, never because of an error.
func (s *Store) Logout() error {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if err := os.Remove(filepath.Join(s.dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// SetRemote replaces (or adds) one remote section, keeping all others.
func (s *Store) SetRemote(name string, kv map[string]string) error {
	plain, err := s.Load()
	switch {
	case errors.Is(err, ErrNotConfigured):
		plain = nil
	case err != nil && !errors.Is(err, ErrRecoveredFromBackup):
		return err
	}
	secs, err := rcloneconf.Parse(plain)
	if err != nil {
		return err
	}
	secs[name] = kv
	return s.Save(rcloneconf.Format(secs))
}
