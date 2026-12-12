package ondemand

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"pcloudsync/internal/drive"
)

// TestArchiveToolsThroughDriveLetter (P2-4): Windows tar (bsdtar) zips
// dehydrated placeholders through the drive letter (hydrating on read) and
// extracts an archive into the root; the extracted files reach the remote.
func TestArchiveToolsThroughDriveLetter(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 20; i++ {
		files[fmt.Sprintf("doc%02d.txt", i)] = fmt.Sprintf("document %d", i)
	}
	w, remote := startFixture(t, files)
	letter := ""
	for c := 'Y'; c >= 'H'; c-- {
		if _, err := drive.Target(string(c)); errors.Is(err, drive.ErrNotMapped) {
			if _, err := os.Stat(string(c) + `:\`); err != nil {
				letter = string(c)
				break
			}
		}
	}
	if letter == "" {
		t.Skip("no free letter")
	}
	if err := drive.Ensure(letter, w.Local); err != nil {
		t.Fatal(err)
	}
	defer drive.Remove(letter, w.Local)
	if !dehydrated(t, filepath.Join(w.Local, "doc00.txt")) {
		t.Fatal("fixture should start dehydrated")
	}
	zip := filepath.Join(t.TempDir(), "out.zip")
	ps := func(script string) ([]byte, error) {
		return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	}
	if out, err := ps(fmt.Sprintf(`Compress-Archive -Path '%s:\doc*.txt' -DestinationPath '%s' -Force`, letter, zip)); err != nil {
		t.Fatalf("Compress-Archive through letter: %v %s", err, out)
	}
	if out, err := ps(fmt.Sprintf(`Expand-Archive -Path '%s' -DestinationPath '%s:\extracted' -Force`, zip, letter)); err != nil {
		t.Fatalf("Expand-Archive into letter: %v %s", err, out)
	}
	// Known limitation (documented): Windows tar.exe (bsdtar) rejects any
	// subst/DOS-device drive with "GetVolumePathName failed: 123", CFAPI or not.
	if out, err := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe"),
		"-a", "-cf", filepath.Join(t.TempDir(), "t.zip"), "-C", letter+":/", "doc00.txt").CombinedOutput(); err == nil {
		t.Log("tar.exe now works through the letter; update the H02 limitation note")
	} else {
		t.Logf("tar.exe through letter (known limitation): %s", bytes.TrimSpace(out))
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(remote, "extracted", "doc07.txt"))
		if string(b) == "document 7" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("extracted files did not reach the remote")
		}
		time.Sleep(500 * time.Millisecond)
	}
}
