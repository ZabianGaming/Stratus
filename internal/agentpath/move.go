package agentpath

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// The data folder was %LOCALAPPDATA%\PcloudSync up to 0.3.0 and is
// %LOCALAPPDATA%\Stratus since MovedIn (ADR-0024).
const (
	MovedIn    = "0.3.1"
	dataName   = "Stratus"
	legacyName = "PcloudSync"
	agentName  = "agent"
)

// ErrBoth: both folders hold agent data. Nothing is moved or merged; the
// new folder is used.
var ErrBoth = errors.New("both the old and the new data folder hold Stratus data; the new one is used and the old one is left as it is")

func exists(p string) bool {
	_, err := os.Stat(p)
	return !errors.Is(err, os.ErrNotExist)
}

// homeIn picks the agent home under base. Data that was not moved yet (a
// file was in use, say) keeps being used where it is.
func homeIn(base string) string {
	cur, old := filepath.Join(base, dataName, agentName), filepath.Join(base, legacyName, agentName)
	if !exists(cur) && exists(old) {
		return old
	}
	return cur
}

// IdentityHome is the home for identities derived from its path (the Network
// Drive's volume serial). It keeps the old name for good: a new identity
// would make Windows reread every file on the drive.
func IdentityHome() string {
	if h := os.Getenv("PCS_HOME"); h != "" {
		return h
	}
	return filepath.Join(os.Getenv("LOCALAPPDATA"), legacyName, agentName)
}

// Rebase maps a path saved before the move to where that file is now.
func Rebase(p string) string {
	if os.Getenv("PCS_HOME") != "" {
		return p
	}
	return rebaseIn(os.Getenv("LOCALAPPDATA"), p)
}

func rebaseIn(base, p string) string {
	old, cur := filepath.Join(base, legacyName, agentName), homeIn(base)
	c := filepath.Clean(p)
	if strings.EqualFold(c, old) {
		return cur
	}
	if len(c) > len(old) && strings.EqualFold(c[:len(old)+1], old+`\`) {
		return cur + c[len(old):]
	}
	return p
}

// MoveData brings the data folder to its new name. Only the keeper calls it,
// holding the keeper lock and before anything else runs. olderInstalled: an
// installed version from before the move could still start (a rollback), so
// the old name stays as a hidden link to the new folder; it goes once no such
// version is left. moved reports that agent data moved in this call. On an
// error everything keeps working from where Home points, and the next start
// tries again.
func MoveData(olderInstalled bool) (moved bool, err error) {
	if os.Getenv("PCS_HOME") != "" {
		return false, nil
	}
	return moveIn(os.Getenv("LOCALAPPDATA"), olderInstalled)
}

func isLink(p string) bool {
	n, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return false
	}
	a, err := windows.GetFileAttributes(n)
	return err == nil && a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func linksTo(link, dir string) bool {
	t, err := os.Readlink(link)
	return err == nil && strings.EqualFold(filepath.Clean(strings.TrimPrefix(t, `\??\`)), filepath.Clean(dir))
}

func moveIn(base string, olderInstalled bool) (moved bool, err error) {
	if base == "" {
		return false, errors.New("LOCALAPPDATA is not set")
	}
	old, cur := filepath.Join(base, legacyName), filepath.Join(base, dataName)
	if isLink(old) {
		if !linksTo(old, cur) {
			return false, nil // the owner's own link: leave it
		}
		if !olderInstalled {
			err = os.Remove(old) // removes the link only
		}
		return false, errors.Join(err, renameListings(base))
	}
	oldAgent, curAgent := filepath.Join(old, agentName), filepath.Join(cur, agentName)
	if exists(oldAgent) {
		if exists(curAgent) {
			dropStray(oldAgent)
			if exists(oldAgent) {
				return false, ErrBoth
			}
		} else {
			if err := os.MkdirAll(cur, 0o700); err != nil {
				return false, err
			}
			// One rename on one disk: it happens completely or not at all.
			// Windows refuses it while any file inside is open.
			if err := renameRetry(oldAgent, curAgent); err != nil {
				return false, fmt.Errorf("move the data folder: %w", err)
			}
			moved = true
		}
	}
	err = renameListings(base)
	// The rest (the dashboard's browser data) is not needed to sync.
	ents, _ := os.ReadDir(old)
	for _, e := range ents {
		from, to := filepath.Join(old, e.Name()), filepath.Join(cur, e.Name())
		switch {
		case !exists(to):
			if os.MkdirAll(cur, 0o700) == nil {
				os.Rename(from, to)
			}
		case e.Name() == "webview" || e.Name() == "webview-login":
			os.RemoveAll(from)
		}
	}
	os.Remove(old) // only when empty
	if olderInstalled && !exists(old) && exists(curAgent) {
		err = errors.Join(err, makeLink(old, cur))
	}
	return moved, err
}

// dropStray removes an old agent folder that holds nothing but the notes of
// which program is running (a tray that started during the move).
func dropStray(dir string) {
	os.Remove(filepath.Join(dir, "running-tray.txt")) // rewritten at every start
	os.Remove(filepath.Join(dir, "running-keeper.txt"))
	os.Remove(dir) // only when empty
}

func renameRetry(from, to string) (err error) {
	for i := 0; i < 5; i++ {
		if i > 0 {
			time.Sleep(200 * time.Millisecond) // a virus scanner may hold a file briefly
		}
		if err = os.Rename(from, to); err == nil {
			return nil
		}
	}
	return err
}

// renameListings renames the bisync history of syncs with very long paths.
// They run through a short link under <home>\links, and bisync names a sync's
// history after that path. Without this they would ask for a new first sync.
func renameListings(base string) error {
	name := func(dir string) string {
		p := strings.Trim(filepath.Join(base, dir, agentName, "links"), `\/`)
		return strings.NewReplacer(" ", "_", `\`, "_", "/", "_", ":", "_").Replace(p) + "_"
	}
	from, to := name(legacyName), name(dataName)
	files, _ := filepath.Glob(filepath.Join(base, dataName, agentName, "bisync", "*", "*"))
	var errs []error
	for _, f := range files {
		n := filepath.Base(f)
		if len(n) < len(from) || !strings.EqualFold(n[:len(from)], from) {
			continue
		}
		errs = append(errs, os.Rename(f, filepath.Join(filepath.Dir(f), to+n[len(from):])))
	}
	return errors.Join(errs...)
}

// makeLink creates link as a hidden directory junction to target (no admin
// rights needed).
func makeLink(link, target string) (err error) {
	if err := os.Mkdir(link, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(link)
			err = fmt.Errorf("link the old data folder name: %w", err)
		}
	}()
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	// REPARSE_DATA_BUFFER for a mount point: header, name offsets and lengths
	// in bytes, then both names with their terminators.
	sub, show := utf16.Encode([]rune(`\??\`+target)), utf16.Encode([]rune(target))
	names := append(append(append([]uint16{}, sub...), 0), append(show, 0)...)
	le := binary.LittleEndian
	b := le.AppendUint32(nil, windows.IO_REPARSE_TAG_MOUNT_POINT)
	for _, v := range []int{8 + 2*len(names), 0, 0, 2 * len(sub), 2*len(sub) + 2, 2 * len(show)} {
		b = le.AppendUint16(b, uint16(v))
	}
	for _, v := range names {
		b = le.AppendUint16(b, v)
	}
	var n uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &b[0], uint32(len(b)), nil, 0, &n, nil)
	windows.CloseHandle(h)
	if err != nil {
		return err
	}
	windows.SetFileAttributes(name, windows.FILE_ATTRIBUTE_HIDDEN|windows.FILE_ATTRIBUTE_DIRECTORY)
	return nil
}
