//go:build windows

package ondemand

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/rclone/rclone/cmd/ondemand/internal/cfapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func requirePlatformE2E(t *testing.T) {
	t.Helper()
	if err := cfapi.PrepareProcess(); err != nil {
		t.Skipf("Windows CFAPI unavailable: %v", err)
	}
}

func configurePlatformDaemon(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func interruptPlatformDaemon(p *os.Process) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(p.Pid))
}

// platformIsMounted checks for an rclone ondemand sync root at mountDir. The
// RootID is random and private to the running engine, so the upstream check
// (IsRegistered with an empty RootID) could never match.
func platformIsMounted(mountDir, _ string) bool {
	provider, identity, ok, err := cfapi.NativeRootInfo(mountDir)
	return err == nil && ok && provider == "rclone" && strings.HasPrefix(identity, "rclone-ondemand:")
}

func platformAssertDehydrated(t *testing.T, mountDir, rel string) {
	t.Helper()
	ent, err := cfapi.NewPlatform().Stat(mountDir, rel)
	require.NoError(t, err)
	assert.Equal(t, int64(0), ent.OnDisk, "expected %s to have 0 bytes on disk", rel)
}

func platformAssertHydrated(t *testing.T, mountDir, rel string) {
	t.Helper()
	ent, err := cfapi.NewPlatform().Stat(mountDir, rel)
	require.NoError(t, err)
	assert.True(t, ent.IsFullyHydrated(), "expected %s to be hydrated", rel)
}

func platformAssertUnmounted(t *testing.T, mountDir, _ string) {
	t.Helper()
	_, err := os.ReadDir(mountDir)
	require.NoError(t, err, "readdir on disconnected sync root failed")
}

func platformSafetyCleanup(_ string) {}
