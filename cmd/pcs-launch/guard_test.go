package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/single"
)

func TestForeignNamesOnlyAProgramOutsideThisCopy(t *testing.T) {
	dev := `C:\Tools\pCloud Sync`
	inst := `C:\Users\u\AppData\Local\Programs\Stratus`
	for _, c := range []struct {
		root  string
		progs []string
		want  string
	}{
		{dev, nil, ""},
		{dev, []string{`c:\tools\PCLOUD SYNC\app\pcs-agent.exe`}, ""},                     // this copy (case differs)
		{inst, []string{inst + `\versions\0.1.1\pcs-agent.exe`}, ""},                      // installed, any version
		{dev, []string{inst + `\versions\0.1.0\pcs-agent.exe`}, inst + `\versions\0.1.0`}, // the installed copy
		{inst, []string{"", dev + `\app\pcs-tray.exe`}, dev + `\app`},                     // a dev build
		{dev, []string{""}, ""}, // older copy: unknown
		{dev, []string{`C:\Tools\pCloud Sync2\app\pcs-agent.exe`}, `C:\Tools\pCloud Sync2\app`}, // prefix is not inside
	} {
		if got := foreign(c.root, c.progs); got != c.want {
			t.Errorf("foreign(%s, %v) = %q, want %q", c.root, c.progs, got, c.want)
		}
	}
}

func TestOtherCopyRunningOnTheSameDataIsReported(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h) // own lock names and home, so nothing real is seen
	root := `C:\Tools\pCloud Sync`
	other := `C:\Users\u\AppData\Local\Programs\Stratus\versions\0.1.0\pcs-agent.exe`
	os.WriteFile(filepath.Join(h, "running-keeper.txt"), []byte(other), 0o600)
	if d := otherCopy(root); d != "" {
		t.Fatalf("nothing holds the lock, reported %q", d)
	}
	release, err := single.Acquire("pcs-keeper" + agentpath.Suffix())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if d := otherCopy(root); d != filepath.Dir(other) {
		t.Fatalf("other copy = %q", d)
	}
	if !strings.Contains(otherCopyMessage(filepath.Dir(other)), "Quit Stratus") {
		t.Fatal("message does not say how to quit")
	}
	// This copy's own keeper: launch goes ahead (it opens the dashboard).
	os.WriteFile(filepath.Join(h, "running-keeper.txt"), []byte(root+`\app\pcs-agent.exe`), 0o600)
	if d := otherCopy(root); d != "" {
		t.Fatalf("own copy reported as other: %q", d)
	}
}
