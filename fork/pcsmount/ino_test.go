//go:build windows

package pcsmount

import (
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/vfs"
)

// fakeNode is a vfs.Node with only what stableIno reads.
type fakeNode struct {
	vfs.Node
	ino   uint64
	entry fs.DirEntry
}

func (n fakeNode) Inode() uint64          { return n.ino }
func (n fakeNode) DirEntry() fs.DirEntry { return n.entry }

func withID(id string) fs.DirEntry { return fs.NewDir("x", time.Time{}).SetID(id) }

// Each item's file ID comes from its pCloud ID, so Windows sees the same file
// after every mount (ADR-0023); items without one get rclone's counter in a
// range no pCloud ID can reach.
func TestStableInoFromPcloudID(t *testing.T) {
	const counter = 0x8e
	for _, c := range []struct {
		name  string
		entry fs.DirEntry
		want  uint64
	}{
		{"file", withID("f12345"), 12345},
		{"folder", withID("d77"), 77 | 1<<62},
		{"root folder", withID("d0"), 1 << 62},
		{"no ID yet", withID(""), counter | 1<<63},
		{"unknown ID form", withID("x9"), counter | 1<<63},
		{"bad number", withID("f12a"), counter | 1<<63},
		{"ID too large", withID("f4611686018427387904"), counter | 1<<63},
		{"no entry", nil, counter | 1<<63},
	} {
		if got := stableIno(fakeNode{ino: counter, entry: c.entry}); got != c.want {
			t.Errorf("%s: got %#x, want %#x", c.name, got, c.want)
		}
	}
}
