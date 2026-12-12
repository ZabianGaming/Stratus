// Package logrot keeps the agent's own log files bounded (Phase 6): a file
// that would grow past MaxSize is renamed to name.1 (name.1 to name.2, and so
// on) and the oldest beyond Backups is deleted. Engine and mount logs are
// rotated by rclone itself (--log-file-max-size / --log-file-max-backups).
//
// Failure behavior: logging never blocks or fails the caller. If a rotation
// step fails (for example a file held open by an editor), writing continues
// in the current file and rotation is retried on the next write.
package logrot

import (
	"fmt"
	"os"
	"sync"
)

const (
	DefaultMaxSize = 10 << 20
	DefaultBackups = 3
)

// File is an append-only log with size-based rotation. Safe for concurrent use.
type File struct {
	Path    string
	MaxSize int64 // default DefaultMaxSize
	Backups int   // default DefaultBackups

	mu   sync.Mutex
	f    *os.File
	size int64
}

func (l *File) limits() (int64, int) {
	m, b := l.MaxSize, l.Backups
	if m <= 0 {
		m = DefaultMaxSize
	}
	if b <= 0 {
		b = DefaultBackups
	}
	return m, b
}

func (l *File) open() error {
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, fi.Size()
	return nil
}

func (l *File) rotate(backups int) {
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	os.Remove(fmt.Sprintf("%s.%d", l.Path, backups))
	for i := backups - 1; i >= 1; i-- {
		os.Rename(fmt.Sprintf("%s.%d", l.Path, i), fmt.Sprintf("%s.%d", l.Path, i+1))
	}
	os.Rename(l.Path, l.Path+".1")
}

// Write appends p, rotating first if p would push the file past MaxSize.
func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	maxSize, backups := l.limits()
	if l.f == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	if l.size > 0 && l.size+int64(len(p)) > maxSize {
		l.rotate(backups)
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// Close releases the file; a later Write reopens it.
func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// Append writes p to the log at path with default limits, for callers that
// log occasionally and do not keep the file open.
func Append(path string, p []byte) error {
	l := &File{Path: path}
	defer l.Close()
	_, err := l.Write(p)
	return err
}
