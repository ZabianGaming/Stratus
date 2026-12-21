//go:build windows

package pcsmount

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	flog "github.com/rclone/rclone/fs/log"
	"github.com/winfsp/cgofuse/fuse"
)

type recHandler struct{ got []string }

func (h *recHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recHandler) Handle(_ context.Context, r slog.Record) error {
	h.got = append(h.got, r.Message)
	return nil
}
func (h *recHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recHandler) WithGroup(string) slog.Handler      { return h }

// The VFS cache's "cleaned" line is dropped when nothing changed and nothing
// waits to upload (fork P-18); every other line is kept.
func TestUnchangedCacheCleanNotLogged(t *testing.T) {
	rec := &recHandler{}
	h := quietHandler{rec}
	for _, m := range []string{
		"vfs cache: cleaned: objects 36 (was 36) in use 0, to upload 0, uploading 0, total size 47.123Mi (was 47.123Mi)",
		"vfs cache: cleaned: objects 0 (was 0) in use 2, to upload 0, uploading 0, total size 0 (was 0)",
	} {
		_ = h.Handle(context.Background(), slog.NewRecord(time.Time{}, slog.LevelInfo, m, 0))
	}
	keep := []string{
		"vfs cache: cleaned: objects 30 (was 36) in use 0, to upload 0, uploading 0, total size 40Mi (was 47Mi)",
		"vfs cache: cleaned: objects 36 (was 36) in use 1, to upload 1, uploading 0, total size 47Mi (was 47Mi)",
		"pcsindex: built, 54118 items, feed at 1",
	}
	for _, m := range keep {
		_ = h.Handle(context.Background(), slog.NewRecord(time.Time{}, slog.LevelInfo, m, 0))
	}
	if len(rec.got) != len(keep) {
		t.Fatalf("logged %q, want %q", rec.got, keep)
	}
}

// Windows asks for the drive root's link target at every start; without
// --links the answer is "not supported", with no error line (fork P-18).
func TestReadlinkWithoutLinksLogsNothing(t *testing.T) {
	fsys, _, _ := newHeaderFS(t, 100*mib, map[string]int{"a.jpg": 1})
	rec := &recHandler{}
	fs.SetLogger(rec)
	defer fs.SetLogger(quietHandler{flog.Handler})
	if errc, _ := fsys.Readlink("/"); errc != -fuse.ENOSYS {
		t.Fatalf("errc %d, want ENOSYS", errc)
	}
	if len(rec.got) != 0 {
		t.Fatalf("logged %q", rec.got)
	}
}
