//go:build windows

// Package drive gives a sync root its stable per-device drive letter
// (ADR-0002): a per-user DOS device mapping to a folder, equivalent to
// `subst`. CFAPI cannot register a drive root, so the letter points at the
// root folder. Mappings are per logon session; the agent re-creates them at
// startup. A letter that is free is taken; a letter already mapped to the same
// folder is left alone; anything else (a real volume, a network drive, a subst
// to another folder) is refused and never modified.
package drive

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

var (
	ErrNotMapped = errors.New("drive: letter is not mapped")
	ErrInUse     = errors.New("drive: letter is in use by something else")
)

const substPrefix = `\??\`

func device(letter string) (string, error) {
	if len(letter) != 1 || !(letter[0] >= 'A' && letter[0] <= 'Z') {
		return "", fmt.Errorf("drive: invalid letter %q (use one upper-case letter)", letter)
	}
	return letter + ":", nil
}

// Target returns the folder a letter is subst-mapped to. ErrNotMapped if the
// letter is free; ErrInUse (with the device) if it is not a folder mapping.
func Target(letter string) (string, error) {
	dev, err := device(letter)
	if err != nil {
		return "", err
	}
	p, _ := windows.UTF16PtrFromString(dev)
	buf := make([]uint16, 1024)
	n, err := windows.QueryDosDevice(p, &buf[0], uint32(len(buf)))
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return "", ErrNotMapped
	}
	if err != nil {
		return "", err
	}
	first := windows.UTF16ToString(buf[:n])
	if !strings.HasPrefix(first, substPrefix) {
		return "", fmt.Errorf("%w: %s -> %s", ErrInUse, dev, first)
	}
	return strings.TrimPrefix(first, substPrefix), nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func checkTarget(target string) (string, error) {
	if !filepath.IsAbs(target) || strings.HasPrefix(target, `\\`) {
		return "", fmt.Errorf("drive: target must be an absolute local path: %q", target)
	}
	fi, err := os.Stat(target)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("drive: target is not an existing folder: %q", target)
	}
	return filepath.Clean(target), nil
}

// Ensure maps letter to target unless it already is.
func Ensure(letter, target string) error {
	dev, err := device(letter)
	if err != nil {
		return err
	}
	target, err = checkTarget(target)
	if err != nil {
		return err
	}
	cur, err := Target(letter)
	switch {
	case err == nil && samePath(cur, target):
		return nil
	case err == nil:
		return fmt.Errorf("%w: %s is mapped to %s", ErrInUse, dev, cur)
	case !errors.Is(err, ErrNotMapped):
		return err
	}
	d, _ := windows.UTF16PtrFromString(dev)
	t, _ := windows.UTF16PtrFromString(target)
	if err := windows.DefineDosDevice(0, d, t); err != nil {
		return fmt.Errorf("drive: map %s: %w", dev, err)
	}
	if cur, err := Target(letter); err != nil || !samePath(cur, target) {
		return fmt.Errorf("drive: mapping %s did not take effect", dev)
	}
	return nil
}

// Remove deletes the mapping only if it points at target.
func Remove(letter, target string) error {
	dev, err := device(letter)
	if err != nil {
		return err
	}
	cur, err := Target(letter)
	if errors.Is(err, ErrNotMapped) {
		return nil
	}
	if err != nil {
		return err
	}
	if !samePath(cur, target) {
		return fmt.Errorf("%w: %s is mapped to %s, not %s", ErrInUse, dev, cur, target)
	}
	d, _ := windows.UTF16PtrFromString(dev)
	t, _ := windows.UTF16PtrFromString(substPrefix + cur)
	return windows.DefineDosDevice(windows.DDD_REMOVE_DEFINITION|windows.DDD_EXACT_MATCH_ON_REMOVE|windows.DDD_RAW_TARGET_PATH, d, t)
}
