package engine

// Regression tests for pcs fork patch P-08 (cross-device write gate). Before it
// the engine wrote to the cloud at any time, so a full-mirror PC running
// bisync under the lease could overwrite a file this engine had just uploaded.

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWriteGateHoldsRemoteWritesUntilOpened(t *testing.T) {
	r := newSafetyRig(t, func(c *Config) { c.WriteGate = true })
	assert.Equal(t, "closed", r.eng.Status().WriteGate)

	// Remote-to-local work is not gated: a new cloud file still appears.
	require.NoError(t, os.WriteFile(filepath.Join(r.remoteDir, "cloud-new.txt"), []byte("c"), 0o644))
	// Local changes that would write the cloud are held.
	r.plat.putOrdinary("local-new.txt", []byte("l"), time.Now().Add(-time.Hour))
	r.plat.deleteLocalEntry("f00.txt")
	_ = r.eng.SyncOnce(r.ctx)

	_, err := r.plat.Stat(r.localRoot, "cloud-new.txt")
	assert.NoError(t, err, "download side must not be gated")
	_, err = os.Stat(filepath.Join(r.remoteDir, "local-new.txt"))
	assert.True(t, os.IsNotExist(err), "upload happened with the gate closed")
	_, err = os.Stat(filepath.Join(r.remoteDir, "f00.txt"))
	assert.NoError(t, err, "remote delete happened with the gate closed")
	assert.Equal(t, 2, r.eng.Status().WritesWaiting)

	require.NoError(t, r.eng.SetWriteGate(true))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	_, err = os.Stat(filepath.Join(r.remoteDir, "local-new.txt"))
	assert.NoError(t, err, "held upload was dropped")
	_, err = os.Stat(filepath.Join(r.remoteDir, "f00.txt"))
	assert.True(t, os.IsNotExist(err), "held remote delete was dropped")
	assert.Equal(t, 0, r.eng.Status().WritesWaiting)
	assert.Equal(t, "open", r.eng.Status().WriteGate)
}

func TestWriteGateClosedMidPassStopsFurtherWrites(t *testing.T) {
	r := newSafetyRig(t, func(c *Config) { c.WriteGate = true })
	for i := 0; i < 3; i++ {
		r.plat.putOrdinary(fmt.Sprintf("up%d.txt", i), []byte("x"), time.Now().Add(-time.Hour))
	}
	// Gate open at planning time, closed before execution (lease lost).
	require.NoError(t, r.eng.SetWriteGate(true))
	require.NoError(t, r.eng.SetWriteGate(false))
	_ = r.eng.SyncOnce(r.ctx)
	for i := 0; i < 3; i++ {
		_, err := os.Stat(filepath.Join(r.remoteDir, fmt.Sprintf("up%d.txt", i)))
		assert.True(t, os.IsNotExist(err))
	}
	assert.Equal(t, safetyFiles, r.remoteCount(t))
}

func TestWriteGateDisabledByDefault(t *testing.T) {
	r := newSafetyRig(t, nil)
	assert.Equal(t, "", r.eng.Status().WriteGate)
	assert.Error(t, r.eng.SetWriteGate(true))
	r.plat.putOrdinary("free.txt", []byte("x"), time.Now().Add(-time.Hour))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	_, err := os.Stat(filepath.Join(r.remoteDir, "free.txt"))
	assert.NoError(t, err)
}

// pcs P-10: an approval given while the gate is closed must still apply once
// the gate opens. Before the fix the closed-gate pass used the approval up and
// the open-gate pass held the same deletions again, forever.
func TestApprovedDeletesWaitForGateAndStillApply(t *testing.T) {
	r := newSafetyRig(t, func(c *Config) { c.WriteGate = true })
	for i := 0; i < 20; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	_ = r.eng.SyncOnce(r.ctx)
	b := r.eng.Status().DeletesBlocked
	require.NotNil(t, b)
	r.eng.ApproveDeletes(b.Local, b.Remote)

	_ = r.eng.SyncOnce(r.ctx) // gate still closed
	assert.Equal(t, safetyFiles, r.remoteCount(t), "remote delete with the gate closed")
	assert.Nil(t, r.eng.Status().DeletesBlocked, "approved deletions held again")
	assert.Equal(t, 20, r.eng.Status().WritesWaiting)

	require.NoError(t, r.eng.SetWriteGate(true))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	assert.Nil(t, r.eng.Status().DeletesBlocked, "approval lost while the gate was closed")
	assert.Equal(t, safetyFiles-20, r.remoteCount(t))

	// Used up: the same count again needs a new approval.
	for i := 20; i < 40; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	_ = r.eng.SyncOnce(r.ctx)
	assert.Equal(t, safetyFiles-20, r.remoteCount(t), "approval applied twice")
}
