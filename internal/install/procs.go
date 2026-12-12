package install

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ourNames are the executables Stratus runs. rclone.exe is only ours when it
// sits next to pcs-agent.exe (a user's own rclone elsewhere is never touched).
var ourNames = map[string]bool{"pcs-agent.exe": true, "pcs-tray.exe": true, "pcs-rclone.exe": true, "rclone.exe": true}

type proc struct {
	pid   uint32
	image string
}

func listProcs() []proc {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []proc
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, windows.MAX_LONG_PATH)
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			out = append(out, proc{e.ProcessID, windows.UTF16ToString(buf[:n])})
		}
		windows.CloseHandle(h)
	}
	return out
}

func under(p, dir string) bool {
	p, dir = strings.ToLower(filepath.Clean(p)), strings.ToLower(filepath.Clean(dir))
	return strings.HasPrefix(p, strings.TrimSuffix(dir, `\`)+`\`)
}

// isOurs: a Stratus process anywhere (an older install or the development
// app folder holds the same single-instance locks), or anything under root.
func isOurs(p proc, root string, everywhere bool) bool {
	if under(p.image, root) {
		return true
	}
	if !everywhere {
		return false
	}
	name := strings.ToLower(filepath.Base(p.image))
	if !ourNames[name] {
		return false
	}
	if name == "rclone.exe" {
		_, err := os.Stat(filepath.Join(filepath.Dir(p.image), "pcs-agent.exe"))
		return err == nil
	}
	return true
}

// StopRunning terminates Stratus processes (never the caller) and waits until
// they are gone. Killing the keeper closes its Job Object, which ends the core
// and every engine and bisync run with it; all of them recover on restart
// (Phase 5 fault tests).
func StopRunning(root string, everywhere bool) int {
	self := windows.GetCurrentProcessId()
	parent := parentPID(self)
	var victims []uint32
	for _, p := range listProcs() {
		if p.pid == self || p.pid == parent || !isOurs(p, root, everywhere) {
			continue
		}
		if strings.EqualFold(filepath.Base(p.image), LauncherName) {
			continue // a launcher waiting on the agent exits by itself
		}
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, p.pid)
		if err != nil {
			continue
		}
		windows.TerminateProcess(h, 1)
		windows.WaitForSingleObject(h, 5000)
		windows.CloseHandle(h)
		victims = append(victims, p.pid)
	}
	// Give Windows a moment to release file handles in the version folder.
	if len(victims) > 0 {
		time.Sleep(500 * time.Millisecond)
	}
	return len(victims)
}

func parentPID(pid uint32) uint32 {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID == pid {
			return e.ParentProcessID
		}
	}
	return 0
}
