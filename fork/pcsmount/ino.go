//go:build windows

package pcsmount

import (
	"strconv"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/vfs"
)

// Ranges of the file IDs stableIno gives: pCloud folders have the 1<<62 bit,
// items without a pCloud ID the 1<<63 bit, so the three never meet.
const (
	folderBit   = uint64(1) << 62
	fallbackBit = uint64(1) << 63
)

// stableIno is the file ID Windows sees for node (WinFsp IndexNumber). It comes
// from the item's pCloud ID (files "f123" → 123, folders "d123" → 123|1<<62),
// so it is the same at every mount and Windows keeps what it learned about the
// file (ADR-0023). An item with no such ID (written through the drive and not
// uploaded yet, or a non-pCloud remote) keeps rclone's counter, |1<<63.
func stableIno(node vfs.Node) uint64 {
	if e := node.DirEntry(); e != nil {
		if ider, ok := e.(fs.IDer); ok {
			if id := ider.ID(); len(id) > 1 {
				if n, err := strconv.ParseUint(id[1:], 10, 62); err == nil {
					switch id[0] {
					case 'f':
						return n
					case 'd':
						return n | folderBit
					}
				}
			}
		}
	}
	return node.Inode() | fallbackBit
}
