//go:build windows

// Package watch reports that something changed under a folder (recursive
// ReadDirectoryChangesW). Events are hints only: callers debounce them and
// still reconcile on a schedule (AGENTS.md).
package watch

import (
	"context"

	"golang.org/x/sys/windows"
)

// Watch sends a value (coalesced) whenever dir's subtree changes, until ctx
// ends; then the channel is closed.
func Watch(ctx context.Context, dir string) (<-chan struct{}, error) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	out := make(chan struct{}, 1)
	go func() {
		<-ctx.Done()
		windows.CancelIoEx(h, nil)
	}()
	go func() {
		defer close(out)
		defer windows.CloseHandle(h)
		buf := make([]byte, 64<<10)
		const mask = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
		for ctx.Err() == nil {
			var n uint32
			err := windows.ReadDirectoryChanges(h, &buf[0], uint32(len(buf)), true, mask, &n, nil, 0)
			if err != nil || ctx.Err() != nil {
				return // folder gone or cancelled; the scheduled reconcile still runs
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out, nil
}
