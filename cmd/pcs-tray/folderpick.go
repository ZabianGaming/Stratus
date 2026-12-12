package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pickFolder shows the standard Windows folder picker (IFileOpenDialog with
// FOS_PICKFOLDERS) owned by the dashboard window and returns the chosen path,
// or "" when the user cancels. It must run on the window's UI thread, which
// webview2 has already initialised as a COM STA; the dialog runs its own
// modal loop there, as any Windows modal dialog does. start, if it names an
// existing folder (or its parent does), is where the dialog opens.
func pickFolder(owner uintptr, title, start string) (string, error) {
	ole32 := windows.NewLazySystemDLL("ole32.dll")
	// S_FALSE (already initialised on this thread) is fine; balance it either way.
	if hr, _, _ := ole32.NewProc("CoInitializeEx").Call(0, 0x2); int32(hr) >= 0 {
		defer ole32.NewProc("CoUninitialize").Call()
	}
	clsid := windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iid := windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	var dlg *comObj
	if hr, _, _ := ole32.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 0x1 /*CLSCTX_INPROC_SERVER*/, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&dlg))); int32(hr) < 0 {
		return "", hresult("CoCreateInstance", hr)
	}
	defer vcall(dlg, 2) // Release

	const fosPickFolders, fosForceFileSystem, fosPathMustExist = 0x20, 0x40, 0x800
	var opts uint32
	vcall(dlg, 10, uintptr(unsafe.Pointer(&opts))) // GetOptions
	vcall(dlg, 9, uintptr(opts|fosPickFolders|fosForceFileSystem|fosPathMustExist))
	if t, err := syscall.UTF16PtrFromString(title); err == nil {
		vcall(dlg, 17, uintptr(unsafe.Pointer(t))) // SetTitle
	}
	if item := shellItem(existingDir(start)); item != nil {
		vcall(dlg, 12, uintptr(unsafe.Pointer(item))) // SetFolder
		vcall(item, 2)
	}
	hr := vcall(dlg, 3, owner)    // Show
	if uint32(hr) == 0x800704C7 { // HRESULT_FROM_WIN32(ERROR_CANCELLED)
		return "", nil
	}
	if int32(hr) < 0 {
		return "", hresult("Show", hr)
	}
	var item *comObj
	if hr := vcall(dlg, 20, uintptr(unsafe.Pointer(&item))); int32(hr) < 0 { // GetResult
		return "", hresult("GetResult", hr)
	}
	defer vcall(item, 2)
	var p *uint16
	const sigdnFileSysPath = 0x80058000
	if hr := vcall(item, 5, sigdnFileSysPath, uintptr(unsafe.Pointer(&p))); int32(hr) < 0 { // GetDisplayName
		return "", hresult("GetDisplayName", hr)
	}
	defer ole32.NewProc("CoTaskMemFree").Call(uintptr(unsafe.Pointer(p)))
	return windows.UTF16PtrToString(p), nil
}

// existingDir returns path or its nearest existing ancestor, or "".
func existingDir(path string) string {
	if path == "" {
		return ""
	}
	for p := filepath.Clean(path); ; {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
		parent := filepath.Dir(p)
		if parent == p {
			return ""
		}
		p = parent
	}
}

func shellItem(path string) *comObj {
	if path == "" {
		return nil
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	iid := windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
	var item *comObj
	hr, _, _ := windows.NewLazySystemDLL("shell32.dll").NewProc("SHCreateItemFromParsingName").Call(
		uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 {
		return nil
	}
	return item
}

// comObj is a COM interface pointer: its first field is the vtable.
type comObj struct{ vtbl *[32]uintptr }

// vcall calls method i of a COM object's vtable.
func vcall(obj *comObj, i int, args ...uintptr) uintptr {
	r, _, _ := syscall.SyscallN(obj.vtbl[i], append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	return r
}

func hresult(op string, hr uintptr) error {
	return errors.New("folder picker: " + op + " failed: " + windows.Errno(hr&0xFFFF).Error())
}
