//go:build windows

// Package single enforces one instance per user with a named mutex in the
// session-local namespace. The kernel releases it if the process dies, so a
// crash never blocks the restart.
package single

import (
	"errors"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/winfs"
)

var ErrRunning = errors.New("another instance is already running")

// Acquire takes Local\<name>-<user SID>. The returned func releases it.
func Acquire(name string) (func(), error) {
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		return nil, err
	}
	p, err := windows.UTF16PtrFromString(`Local\` + name + "-" + sid)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

// Held reports whether some process holds the lock Acquire(name) would take,
// without taking it.
func Held(name string) bool {
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		return false
	}
	p, err := windows.UTF16PtrFromString(`Local\` + name + "-" + sid)
	if err != nil {
		return false
	}
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, p)
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}
