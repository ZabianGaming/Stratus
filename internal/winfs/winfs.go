//go:build windows

// Package winfs holds the small Windows filesystem primitives the agent relies
// on for credential and state files: user-only directories and crash-safe
// atomic replacement.
package winfs

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// CurrentUserSID returns the SID string of the process token's user.
func CurrentUserSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return u.User.Sid.String(), nil
}

// PrivateSDDL grants full control to the current user and SYSTEM only, with
// inheritance blocked (D:P) and inherited by children (OICI).
func PrivateSDDL() (string, error) {
	sid, err := CurrentUserSID()
	if err != nil {
		return "", err
	}
	return "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)", nil
}

// MkdirPrivate creates dir (and parents) and applies the private DACL to dir,
// replacing whatever DACL an existing directory had.
func MkdirPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sddl, err := PrivateSDDL()
	if err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil)
}

// WriteFileAtomic writes data to a temp file in the same directory, flushes it
// to disk, then replaces path with MoveFileEx(REPLACE_EXISTING|WRITE_THROUGH).
// A crash leaves either the old or the new file, never a partial one. The new
// file inherits the directory's DACL.
func WriteFileAtomic(path string, data []byte) (err error) {
	var r [6]byte
	rand.Read(r[:])
	tmp := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+"."+hex.EncodeToString(r[:])+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	from, _ := windows.UTF16PtrFromString(tmp)
	to, _ := windows.UTF16PtrFromString(path)
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
