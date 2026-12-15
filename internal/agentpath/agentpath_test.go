package agentpath

import (
	"os"
	"testing"
)

func TestRecordRunningNamesThisProgram(t *testing.T) {
	t.Setenv("PCS_HOME", t.TempDir())
	if Running("keeper") != "" {
		t.Fatal("recorded before anything ran")
	}
	RecordRunning("keeper")
	exe, _ := os.Executable()
	if got := Running("keeper"); got != exe {
		t.Fatalf("Running = %q, want %q", got, exe)
	}
}
