//go:build windows

package pcsmount

import (
	"context"
	"log/slog"
	"regexp"

	"github.com/rclone/rclone/fs"
	flog "github.com/rclone/rclone/fs/log"
)

// Fork P-18: the VFS cache logs "vfs cache: cleaned: ..." at every poll (15 s
// on the Network Drive), most of a drive's log. quietHandler drops the lines
// where nothing changed and nothing waits to upload; the others still log.

var cleanedIdle = regexp.MustCompile(`^vfs cache: cleaned: objects (\d+) \(was (\d+)\) in use \d+, to upload 0, uploading 0, total size (\S+) \(was (\S+)\)$`)

func unchangedClean(msg string) bool {
	m := cleanedIdle.FindStringSubmatch(msg)
	return m != nil && m[1] == m[2] && m[3] == m[4]
}

type quietHandler struct{ slog.Handler }

func (h quietHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelInfo && unchangedClean(r.Message) {
		return nil
	}
	return h.Handler.Handle(ctx, r)
}

func (h quietHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return quietHandler{h.Handler.WithAttrs(as)}
}

func (h quietHandler) WithGroup(name string) slog.Handler {
	return quietHandler{h.Handler.WithGroup(name)}
}

func init() {
	fs.SetLogger(quietHandler{flog.Handler})
}
