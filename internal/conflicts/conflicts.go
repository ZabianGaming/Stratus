//go:build windows

// Package conflicts lists and resolves conflict copies made by the CFAPI
// engine ("name (conflict <time>).ext"), the pair init ("name (conflict local
// <time>).ext") and bisync ("name.conflictN.ext"). Resolutions never destroy
// data: replaced or discarded files go to the Recycle Bin, and the sync engines
// carry the deletion to pCloud's trash.
package conflicts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Action string

const (
	KeepBoth Action = "keep-both" // rename the copy to "name (copy N).ext"
	UseThis  Action = "use-this"  // the copy replaces the original (original to Recycle Bin)
	Discard  Action = "discard"   // the copy goes to the Recycle Bin
)

var (
	parenRe   = regexp.MustCompile(`^(.*) \(conflict (?:local )?[0-9]{8}-[0-9]{6}\)(\.[^.]*)?$`)
	bisyncRe  = regexp.MustCompile(`^(.*)\.conflict[0-9]+(\.[^.]*)?$`)
	ErrUnsafe = errors.New("conflicts: path is not a conflict copy inside a synced folder")
)

// OriginalName returns the name the conflict copy belongs to, or "".
func OriginalName(name string) string {
	if m := parenRe.FindStringSubmatch(name); m != nil {
		return m[1] + m[2]
	}
	if m := bisyncRe.FindStringSubmatch(name); m != nil {
		return m[1] + m[2]
	}
	return ""
}

type Conflict struct {
	Copy           string    `json:"copy"`
	Original       string    `json:"original"`
	OriginalExists bool      `json:"original_exists"`
	Size           int64     `json:"size"`
	Modified       time.Time `json:"modified"`
	Folder         string    `json:"folder"`
}

// Find walks the folders (names and attributes only; nothing is hydrated).
func Find(folders []string, limit int) ([]Conflict, error) {
	var out []Conflict
	for _, root := range folders {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable subfolder: skip, keep listing
			}
			if d.IsDir() || len(out) >= limit {
				return nil
			}
			orig := OriginalName(d.Name())
			if orig == "" {
				return nil
			}
			c := Conflict{Copy: p, Original: filepath.Join(filepath.Dir(p), orig), Folder: root}
			if fi, err := d.Info(); err == nil {
				c.Size, c.Modified = fi.Size(), fi.ModTime()
			}
			_, err = os.Lstat(c.Original)
			c.OriginalExists = err == nil
			out = append(out, c)
			return nil
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func inside(p string, folders []string) bool {
	clean := strings.ToLower(filepath.Clean(p))
	for _, f := range folders {
		if strings.HasPrefix(clean, strings.ToLower(filepath.Clean(f))+`\`) {
			return true
		}
	}
	return false
}

// recycle moves a file to the Recycle Bin (replaceable in tests).
var recycle = func(p string) error {
	from, err := windows.UTF16FromString(p)
	if err != nil {
		return err
	}
	from = append(from, 0) // double-NUL terminated list
	op := shFileOpStruct{wFunc: foDelete, pFrom: &from[0], fFlags: fofAllowUndo | fofNoConfirmation | fofSilent | fofNoErrorUI}
	r, _, _ := procSHFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	if r != 0 {
		return fmt.Errorf("recycle %s: shell error %d", p, r)
	}
	if op.fAnyOperationsAborted != 0 {
		return fmt.Errorf("recycle %s: aborted", p)
	}
	return nil
}

func uniqueCopyName(orig string) string {
	ext := filepath.Ext(orig)
	stem := strings.TrimSuffix(orig, ext)
	for i := 1; ; i++ {
		p := fmt.Sprintf("%s (copy %d)%s", stem, i, ext)
		if _, err := os.Lstat(p); err != nil {
			return p
		}
	}
}

// Resolve applies action to a conflict copy inside one of folders.
func Resolve(folders []string, copyPath string, action Action) error {
	copyPath = filepath.Clean(copyPath)
	orig := OriginalName(filepath.Base(copyPath))
	if orig == "" || !inside(copyPath, folders) {
		return ErrUnsafe
	}
	if _, err := os.Lstat(copyPath); err != nil {
		return err
	}
	original := filepath.Join(filepath.Dir(copyPath), orig)
	switch action {
	case Discard:
		return recycle(copyPath)
	case KeepBoth:
		return os.Rename(copyPath, uniqueCopyName(original))
	case UseThis:
		if _, err := os.Lstat(original); err == nil {
			if err := recycle(original); err != nil {
				return err
			}
		}
		return os.Rename(copyPath, original)
	}
	return fmt.Errorf("conflicts: unknown action %q", action)
}

var procSHFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

const (
	foDelete          = 3
	fofSilent         = 0x0004
	fofNoConfirmation = 0x0010
	fofAllowUndo      = 0x0040
	fofNoErrorUI      = 0x0400
)

type shFileOpStruct struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}
