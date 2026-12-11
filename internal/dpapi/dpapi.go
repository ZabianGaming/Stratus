//go:build windows

// Package dpapi wraps CryptProtectData/CryptUnprotectData in CurrentUser scope.
// Only the same Windows user on the same machine can unprotect a blob.
package dpapi

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// entropy binds blobs to this purpose, so a blob made by another program for
// the same user is not accepted here, and ours is not reusable elsewhere.
var entropy = []byte("pcloudsync/rclone-config-password/v1")

func blob(b []byte) *windows.DataBlob {
	if len(b) == 0 {
		return &windows.DataBlob{}
	}
	return &windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
}

func take(out *windows.DataBlob) []byte {
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...)
}

// Protect encrypts secret for the current user.
func Protect(secret []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptProtectData(blob(secret), nil, blob(entropy), 0, nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return nil, err
	}
	return take(&out), nil
}

// Unprotect decrypts a blob made by Protect for the current user.
func Unprotect(b []byte) ([]byte, error) { return unprotectWithEntropy(b, entropy) }

func unprotectWithEntropy(b, ent []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptUnprotectData(blob(b), nil, blob(ent), 0, nil,
		windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	if err != nil {
		return nil, err
	}
	return take(&out), nil
}
