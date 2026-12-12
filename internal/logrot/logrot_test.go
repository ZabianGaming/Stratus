package logrot

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatesAtSizeAndKeepsBackups(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent.log")
	l := &File{Path: p, MaxSize: 100, Backups: 2}
	for i := 0; i < 20; i++ {
		fmt.Fprintf(l, "line %02d %s\n", i, strings.Repeat("x", 20)) // 29 bytes
	}
	l.Close()
	for _, name := range []string{p, p + ".1", p + ".2"} {
		fi, err := os.Stat(name)
		if err != nil || fi.Size() > 100 || fi.Size() == 0 {
			t.Fatalf("%s: %v size %d", name, err, fi.Size())
		}
	}
	if _, err := os.Stat(p + ".3"); !os.IsNotExist(err) {
		t.Fatal("kept more backups than configured")
	}
	cur, _ := os.ReadFile(p)
	if !strings.Contains(string(cur), "line 19") {
		t.Fatal("newest line not in the current file")
	}
	old, _ := os.ReadFile(p + ".1")
	if strings.Contains(string(old), "line 19") || !strings.Contains(string(old), "line 1") {
		t.Fatalf("backup order wrong: %q", old)
	}
}

func TestReopensExistingFileAndCountsItsSize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pair.log")
	os.WriteFile(p, []byte(strings.Repeat("o", 90)), 0o600)
	if err := (&File{Path: p, MaxSize: 100}).appendAndClose([]byte(strings.Repeat("n", 20))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p + ".1"); len(b) != 90 {
		t.Fatalf("existing content not rotated: %d bytes", len(b))
	}
	if b, _ := os.ReadFile(p); string(b) != strings.Repeat("n", 20) {
		t.Fatalf("current file: %q", b)
	}
}

func (l *File) appendAndClose(p []byte) error {
	defer l.Close()
	_, err := l.Write(p)
	return err
}

func TestOversizedSingleWriteStillLands(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.log")
	if err := Append(p, []byte(strings.Repeat("z", 50))); err != nil {
		t.Fatal(err)
	}
	l := &File{Path: p, MaxSize: 10}
	defer l.Close()
	if _, err := l.Write([]byte(strings.Repeat("y", 30))); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); len(b) != 30 {
		t.Fatalf("an entry larger than the limit must still be written whole: %d", len(b))
	}
}
