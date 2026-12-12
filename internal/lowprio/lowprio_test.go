//go:build windows

package lowprio

import (
	"os/exec"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procNtQueryInformationProcess = ntdll.NewProc("NtQueryInformationProcess")
	procGetProcessInformation     = kernel32.NewProc("GetProcessInformation")
)

type prio struct{ class, io, mem uint32 }

func query(t *testing.T, pid uint32) prio {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var p prio
	p.class, _ = windows.GetPriorityClass(h)
	var n uint32
	procNtQueryInformationProcess.Call(uintptr(h), processIoPriority, uintptr(unsafe.Pointer(&p.io)), 4, uintptr(unsafe.Pointer(&n)))
	procGetProcessInformation.Call(uintptr(h), processMemoryPriority, uintptr(unsafe.Pointer(&p.mem)), 4)
	return p
}

// A process started by a lowered agent runs at the same low priorities.
func TestChildrenInheritLowPriority(t *testing.T) {
	if err := Self(); err != nil {
		t.Fatalf("Self: %v", err)
	}
	self := query(t, windows.GetCurrentProcessId())
	if self.class != windows.BELOW_NORMAL_PRIORITY_CLASS || self.io != ioPriorityLow || self.mem != memoryPriorityLow {
		t.Fatalf("self not lowered: %+v", self)
	}
	cmd := exec.Command("cmd.exe", "/c", "ping -n 3 127.0.0.1 >nul")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	if got := query(t, uint32(cmd.Process.Pid)); got != self {
		t.Fatalf("child %+v, want %+v", got, self)
	}
}
