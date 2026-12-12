//go:build windows

package cfapi

import (
	"context"
	"fmt"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// growStack forces the current goroutine's stack to be copied to a larger one.
//
//go:noinline
func growStack(n int) byte {
	var pad [1024]byte
	pad[n%len(pad)] = byte(n)
	if n == 0 {
		return pad[0]
	}
	return growStack(n-1) + pad[n%len(pad)]
}

// TestOverlappedSurvivesStackMove reproduces the Phase 0 live failure
// "Overlapped I/O event is not in a signaled state": an OVERLAPPED that lives
// on the goroutine stack is written by the kernel after the stack has moved,
// so the copy the waiter inspects still reads STATUS_PENDING.
func TestOverlappedSurvivesStackMove(t *testing.T) {
	name := fmt.Sprintf(`\\.\pipe\pcs-ov-test-%d`, time.Now().UnixNano())
	pn, _ := windows.UTF16PtrFromString(name)
	server, err := windows.CreateNamedPipe(pn, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
		windows.PIPE_TYPE_BYTE, 1, 4096, 4096, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(server)
	client, err := windows.CreateFile(pn, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(client)

	ev, _ := windows.CreateEvent(nil, 1, 0, nil)
	f := &protectedFile{h: client, event: ev}
	defer windows.CloseHandle(ev)

	testHookWaitOverlapped = func() {
		growStack(200) // ~200 KiB of frames: the stack is copied at least once
		go func() {
			time.Sleep(50 * time.Millisecond)
			var n uint32
			wov := windows.Overlapped{}
			wev, _ := windows.CreateEvent(nil, 1, 0, nil)
			wov.HEvent = wev
			windows.WriteFile(server, []byte("hello"), &n, &wov)
			windows.WaitForSingleObject(wev, windows.INFINITE)
			windows.CloseHandle(wev)
		}()
	}
	defer func() { testHookWaitOverlapped = nil }()

	buf := make([]byte, 16)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	n, err := f.ReadContext(ctx, buf)
	if err != nil {
		t.Fatalf("read failed after stack move: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("read %q", buf[:n])
	}
}
