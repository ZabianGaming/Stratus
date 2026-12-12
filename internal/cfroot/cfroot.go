//go:build windows

// Package cfroot inspects Windows Cloud Files sync-root registrations, so the
// agent can refuse a root folder that is (or is inside) another provider's
// sync root, such as OneDrive, before any engine starts (ADR-0004: only one
// engine may own a subtree).
package cfroot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	cldapi                  = windows.NewLazySystemDLL("cldapi.dll")
	procGetSyncRootInfo     = cldapi.NewProc("CfGetSyncRootInfoByPath")
	hresultNotUnderSyncRoot = uintptr(0x80070186) // ERROR_CLOUD_FILE_NOT_UNDER_SYNC_ROOT
	hresultNotFound         = uintptr(0x80070490) // ERROR_NOT_FOUND
	hresultFileNotFound     = uintptr(0x80070002)
	hresultPathNotFound     = uintptr(0x80070003)
	// ERROR_INVALID_FUNCTION: the Cloud Files filter is not attached to this
	// volume because no sync root was ever registered on it (seen on a data
	// drive root, 2026-12-12). Nothing there can be a sync root.
	hresultInvalidFunction = uintptr(0x80070001)
)

// CF_SYNC_ROOT_STANDARD_INFO (cfapi.h), followed by the variable identity.
type standardInfo struct {
	SyncRootFileID         int64
	HydrationPolicy        uint16
	HydrationPolicyMod     uint16
	PopulationPolicy       uint16
	PopulationPolicyMod    uint16
	InSyncPolicy           uint32
	HardLinkPolicy         uint32
	ProviderStatus         uint32
	ProviderName           [256]uint16
	ProviderVersion        [256]uint16
	SyncRootIdentityLength uint32
	SyncRootIdentity       [4096]byte
}

type Info struct {
	Registered bool
	Provider   string
	Identity   string
}

// Lookup reports the sync root that path is, or is inside.
func Lookup(path string) (Info, error) {
	if err := procGetSyncRootInfo.Find(); err != nil {
		return Info{}, fmt.Errorf("cfroot: Cloud Files API unavailable: %w", err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return Info{}, err
	}
	var buf standardInfo
	var n uint32
	hr, _, _ := procGetSyncRootInfo.Call(uintptr(unsafe.Pointer(p)), 1, // CF_SYNC_ROOT_INFO_STANDARD (BASIC = 0)
		uintptr(unsafe.Pointer(&buf)), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n)))
	switch uint32(hr) {
	case 0:
	case uint32(hresultNotUnderSyncRoot), uint32(hresultNotFound), uint32(hresultFileNotFound), uint32(hresultPathNotFound),
		uint32(hresultInvalidFunction):
		return Info{}, nil
	default:
		return Info{}, fmt.Errorf("cfroot: CfGetSyncRootInfoByPath: HRESULT 0x%08X", uint32(hr))
	}
	idLen := min(int(buf.SyncRootIdentityLength), len(buf.SyncRootIdentity))
	return Info{Registered: true, Provider: windows.UTF16ToString(buf.ProviderName[:]),
		Identity: string(buf.SyncRootIdentity[:idLen])}, nil
}

// IsOurs reports whether info is a root registered by the rclone ondemand engine.
func (i Info) IsOurs() bool {
	return i.Registered && i.Provider == "rclone" && len(i.Identity) > 16 && i.Identity[:16] == "rclone-ondemand:"
}

// CheckCandidate validates a folder before it becomes a sync root: absolute,
// not a drive root, a folder if it exists, and not inside another provider's
// sync root (checked on the nearest existing ancestor).
func CheckCandidate(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("cfroot: %q is not absolute", path)
	}
	clean := filepath.Clean(path)
	if filepath.Dir(clean) == clean {
		return errors.New("cfroot: a drive root cannot be a Cloud Files sync root; use a folder and a drive letter alias")
	}
	probe := clean
	if fi, err := os.Stat(clean); err == nil {
		if !fi.IsDir() {
			return fmt.Errorf("cfroot: %q is not a folder", clean)
		}
	} else {
		for {
			parent := filepath.Dir(probe)
			if parent == probe {
				break
			}
			probe = parent
			if _, err := os.Stat(probe); err == nil {
				break
			}
		}
	}
	info, err := Lookup(probe)
	if err != nil {
		return err
	}
	if info.Registered && !info.IsOurs() {
		return fmt.Errorf("cfroot: %q is inside a sync root of provider %q", clean, info.Provider)
	}
	return nil
}
