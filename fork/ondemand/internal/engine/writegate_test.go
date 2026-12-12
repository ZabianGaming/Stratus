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
