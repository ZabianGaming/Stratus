//go:build windows

// Package lowprio runs the agent's background work at low priority, so games
// and other foreground programs always get the CPU, disk and memory first
// (Phase 5, owner request). The keeper and core lower themselves at start.
// Windows passes all three settings (below-normal CPU class, low I/O priority,
// low memory priority) to every process they create: rclone bisync runs, the
// Cloud Files engine and mounts (verified by TestChildrenInheritLowPriority).
//
// Failure behavior: best effort. If Windows refuses a change the work still
// runs at normal priority; nothing else depends on it.
package lowprio

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processIoPriority     = 33 // PROCESS_INFORMATION_CLASS ProcessIoPriority (ntdll)
	ioPriorityLow         = 1  // IoPriorityVeryLow=0, Low=1, Normal=2
	processMemoryPriority = 0  // PROCESS_INFORMATION_CLASS for Get/SetProcessInformation
	memoryPriorityLow     = 2  // MEMORY_PRIORITY_LOW
)

var (
	ntdll                       = windows.NewLazySystemDLL("ntdll.dll")
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procNtSetInformationProcess = ntdll.NewProc("NtSetInformationProcess")
	procSetProcessInformation   = kernel32.NewProc("SetProcessInformation")
)

func lower(h windows.Handle) error {
	var first error
	keep := func(err error) {
		if first == nil {
			first = err
		}
	}
	if err := windows.SetPriorityClass(h, windows.BELOW_NORMAL_PRIORITY_CLASS); err != nil {
		keep(err)
	}
	io := uint32(ioPriorityLow)
	if st, _, _ := procNtSetInformationProcess.Call(uintptr(h), processIoPriority, uintptr(unsafe.Pointer(&io)), 4); st != 0 {
		keep(windows.NTStatus(st))
	}
	mem := uint32(memoryPriorityLow)
	if r, _, err := procSetProcessInformation.Call(uintptr(h), processMemoryPriority, uintptr(unsafe.Pointer(&mem)), 4); r == 0 {
		keep(err)
	}
	return first
}

// Self lowers the current process.
func Self() error { return lower(windows.CurrentProcess()) }
