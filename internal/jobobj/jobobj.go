//go:build windows

// Package jobobj puts the calling process in a new kill-on-close Job Object.
// Every child started afterwards inherits the job (nested jobs, Windows 8+),
// so when the process dies for any reason, the kernel terminates all of its
// descendants: no orphaned rclone workers survive an agent crash.
package jobobj

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// JoinNew creates the job, assigns the current process to it and returns the
// handle. The handle must stay open (it is non-inheritable) for the process
// lifetime; closing it kills the job.
func JoinNew() (windows.Handle, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	// BREAKAWAY_OK lets the updater start Setup outside the job (it must outlive
	// the agent it replaces); every other child stays in the job.
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	if err := windows.AssignProcessToJobObject(h, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, nil
}
