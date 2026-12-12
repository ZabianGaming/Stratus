package engine

// Regression tests for pcs fork patch P-03 (fail-closed deletion safety). Each
// reproduces a Phase 0 failure from poc/cfapi_delete_safety.ps1:
//   S-1 remote root missing     -> all pinned local files were deleted
//   S-2 remote root empty       -> all local files were deleted
//   S-3 local mass delete 40/50 -> propagated to the cloud

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/rclone/rclone/backend/local"
	"github.com/rclone/rclone/cmd/ondemand/internal/cfapi"
	"github.com/rclone/rclone/fs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const safetyFiles = 50

type safetyRig struct {
	ctx       context.Context
	eng       *Engine
	plat      *fakePlatform
	f         fs.Fs
	remoteDir string
	localRoot string
}

// newSafetyRig syncs 50 files from a local-backend "remote" into a fake CFAPI
// root, so the remote root can really go missing.
func newSafetyRig(t *testing.T, tune func(*Config)) *safetyRig {
	t.Helper()
	ctx := context.Background()
	remoteDir := filepath.Join(t.TempDir(), "remote")
	require.NoError(t, os.MkdirAll(remoteDir, 0o755))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	for i := 0; i < safetyFiles; i++ {
		p := filepath.Join(remoteDir, fmt.Sprintf("f%02d.txt", i))
		require.NoError(t, os.WriteFile(p, []byte(fmt.Sprintf("data-%d", i)), 0o644))
		require.NoError(t, os.Chtimes(p, now, now))
	}
	f, err := fs.NewFs(ctx, remoteDir)
	require.NoError(t, err)
	plat := newFakePlatform()
	localRoot := filepath.Join(t.TempDir(), "root")
	require.NoError(t, os.MkdirAll(localRoot, 0o755))
	eng, err := newTestEngine(t, remoteDir, plat, f, localRoot, filepath.Join(t.TempDir(), "state"), tune)
	require.NoError(t, err)
	t.Cleanup(func() { _ = eng.Close() })
	require.NoError(t, plat.EnsureRegistered(ctx, cfapi.Registration{Path: localRoot, RootID: "r1"}))
	require.NoError(t, eng.SyncOnce(ctx))
	r := &safetyRig{ctx: ctx, eng: eng, plat: plat, f: f, remoteDir: remoteDir, localRoot: localRoot}
	require.Equal(t, safetyFiles, r.localCount(t))
	return r
}

func (r *safetyRig) localCount(t *testing.T) int {
	t.Helper()
	ents, err := r.plat.Scan(r.ctx, r.localRoot)
	require.NoError(t, err)
	n := 0
	for _, e := range ents {
		if !e.IsDir {
			n++
		}
	}
	return n
}

func (r *safetyRig) remoteCount(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir(r.remoteDir)
	require.NoError(t, err)
	return len(ents)
}

func TestS1MissingRemoteRootNeverDeletesLocal(t *testing.T) {
	r := newSafetyRig(t, nil)
	moved := r.remoteDir + ".away"
	require.NoError(t, os.Rename(r.remoteDir, moved))

	err := r.eng.SyncOnce(r.ctx)
	assert.ErrorIs(t, err, ErrRootUnavailable)
	assert.Equal(t, safetyFiles, r.localCount(t), "local files deleted while remote root was missing")

	require.NoError(t, os.Rename(moved, r.remoteDir))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	assert.Equal(t, safetyFiles, r.localCount(t))
	assert.Equal(t, safetyFiles, r.remoteCount(t))
}

func TestS2EmptyRemoteRootIsBlockedByThreshold(t *testing.T) {
	r := newSafetyRig(t, nil)
	require.NoError(t, os.RemoveAll(r.remoteDir))
	require.NoError(t, os.MkdirAll(r.remoteDir, 0o755))

	_ = r.eng.SyncOnce(r.ctx)
	assert.Equal(t, safetyFiles, r.localCount(t), "local files deleted because the remote root was empty")
	b := r.eng.Status().DeletesBlocked
	require.NotNil(t, b)
	assert.Equal(t, safetyFiles, b.Local)
}

func TestS2EmptyRemoteRootWithoutSentinelFailsClosed(t *testing.T) {
	r := newSafetyRig(t, func(c *Config) { c.RootSentinel = ".pcs-root" })
	// Sentinel present: a normal remote delete goes through.
	require.NoError(t, os.WriteFile(filepath.Join(r.remoteDir, ".pcs-root"), []byte("root"), 0o644))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	require.NoError(t, os.Remove(filepath.Join(r.remoteDir, "f00.txt")))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	assert.Equal(t, safetyFiles-1, r.localCount(t))

	// Root replaced by an empty folder (sentinel gone): even one delete is refused.
	require.NoError(t, os.RemoveAll(r.remoteDir))
	require.NoError(t, os.MkdirAll(r.remoteDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(r.remoteDir, "f01.txt"), []byte("data-1"), 0o644))
	err := r.eng.SyncOnce(r.ctx)
	assert.ErrorIs(t, err, ErrRootUnavailable)
	assert.Equal(t, safetyFiles-1, r.localCount(t))
}

func TestS3LocalMassDeleteIsHeldForReview(t *testing.T) {
	r := newSafetyRig(t, nil)
	for i := 0; i < 40; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	_ = r.eng.SyncOnce(r.ctx)
	assert.Equal(t, safetyFiles, r.remoteCount(t), "mass local delete propagated to the cloud")
	b := r.eng.Status().DeletesBlocked
	require.NotNil(t, b)
	assert.Equal(t, 40, b.Remote)

	// Approving exactly what was reviewed lets the next pass apply it once.
	r.eng.ApproveDeletes(b.Local, b.Remote)
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	assert.Equal(t, safetyFiles-40, r.remoteCount(t))
	assert.Nil(t, r.eng.Status().DeletesBlocked)
}

func TestApprovalDoesNotCoverLargerDeletion(t *testing.T) {
	r := newSafetyRig(t, nil)
	for i := 0; i < 20; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	_ = r.eng.SyncOnce(r.ctx)
	r.eng.ApproveDeletes(0, 20)
	for i := 20; i < 40; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	_ = r.eng.SyncOnce(r.ctx)
	assert.Equal(t, safetyFiles, r.remoteCount(t), "approval for 20 deletes allowed 40")
}

func TestSmallDeletesStillSync(t *testing.T) {
	r := newSafetyRig(t, nil)
	for i := 0; i < 3; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	require.NoError(t, os.Remove(filepath.Join(r.remoteDir, "f10.txt")))
	require.NoError(t, r.eng.SyncOnce(r.ctx))
	assert.Equal(t, safetyFiles-4, r.remoteCount(t))
	assert.Equal(t, safetyFiles-4, r.localCount(t))
	assert.Nil(t, r.eng.Status().DeletesBlocked)
}

func TestMissingLocalRootFailsClosed(t *testing.T) {
	r := newSafetyRig(t, nil)
	for i := 0; i < 3; i++ {
		r.plat.deleteLocalEntry(fmt.Sprintf("f%02d.txt", i))
	}
	require.NoError(t, os.RemoveAll(r.localRoot)) // e.g. the volume was disconnected
	err := r.eng.SyncOnce(r.ctx)
	assert.ErrorIs(t, err, ErrRootUnavailable)
	assert.Equal(t, safetyFiles, r.remoteCount(t))
}

func TestPartialAndSentinelFilesAreNeverSynced(t *testing.T) {
	r := newSafetyRig(t, func(c *Config) { c.RootSentinel = ".pcs-root" })
	require.NoError(t, os.WriteFile(filepath.Join(r.remoteDir, ".pcs-root"), []byte("root"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(r.remoteDir, "upload.bin.partial"), []byte("x"), 0o644))
	r.plat.putOrdinary("local.doc.partial", []byte("y"), time.Now())
	require.NoError(t, r.eng.SyncOnce(r.ctx))

	_, err := r.plat.Stat(r.localRoot, ".pcs-root")
	assert.ErrorIs(t, err, os.ErrNotExist, "sentinel projected locally")
	_, err = r.plat.Stat(r.localRoot, "upload.bin.partial")
	assert.ErrorIs(t, err, os.ErrNotExist, "remote .partial projected locally")
	_, err = os.Stat(filepath.Join(r.remoteDir, "local.doc.partial"))
	assert.ErrorIs(t, err, os.ErrNotExist, "local .partial uploaded")
}

func TestFullSyncIntervalDefaultsTo15Minutes(t *testing.T) {
	e := &Engine{}
	assert.Equal(t, 15*time.Minute, e.fullSyncInterval())
	e.cfg.FullSyncInterval = 5 * time.Minute
	assert.Equal(t, 5*time.Minute, e.fullSyncInterval())
}

func TestRootUnavailableSchedulesFullRetry(t *testing.T) {
	r := newSafetyRig(t, nil)
	moved := r.remoteDir + ".away"
	require.NoError(t, os.Rename(r.remoteDir, moved))
	_ = r.eng.SyncOnce(r.ctx)
	r.eng.retryMu.Lock()
	_, scheduled := r.eng.retryAfter[fullRetryKey]
	r.eng.retryMu.Unlock()
	assert.True(t, scheduled, "aborted pass did not schedule a full retry")
	assert.False(t, r.eng.takeDueFullRetry(time.Now()), "retry due immediately: no backoff")
	assert.True(t, r.eng.takeDueFullRetry(time.Now().Add(time.Hour)))
}

func TestApproveDeletesQueuesFullPass(t *testing.T) {
	r := newSafetyRig(t, nil)
	_, _ = r.eng.drainRemoteChanges()
	r.eng.ApproveDeletes(0, 5)
	_, full := r.eng.drainRemoteChanges()
	assert.True(t, full, "approval did not request a full pass")
}

// pcs P-06: freeing space never evicts pinned ("always keep") content.
func TestFreeRefusesPinnedFiles(t *testing.T) {
	ctx := context.Background()
	f, err := fs.NewFs(ctx, ":memory:pcs-free-pinned")
	require.NoError(t, err)
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	putRemoteFile(t, f, "keep.txt", []byte("keep"), now)
	putRemoteFile(t, f, "dir/inner.txt", []byte("inner"), now)
	putRemoteFile(t, f, "loose.txt", []byte("loose"), now)
	plat := newFakePlatform()
	localRoot := filepath.Join(t.TempDir(), "root")
	eng, err := newTestEngine(t, ":memory:pcs-free-pinned", plat, f, localRoot, filepath.Join(t.TempDir(), "state"), nil)
	require.NoError(t, err)
	defer func() { _ = eng.Close() }()
	require.NoError(t, plat.EnsureRegistered(ctx, cfapi.Registration{Path: localRoot, RootID: "r1"}))
	require.NoError(t, eng.SyncOnce(ctx))
	for _, rel := range []string{"keep.txt", "dir/inner.txt", "loose.txt"} {
		require.NoError(t, eng.Hydrate(ctx, rel))
	}
	plat.setPin("keep.txt", cfapi.PinPinned)
	plat.setPin("dir", cfapi.PinPinned)

	assert.ErrorIs(t, eng.Dehydrate(ctx, "keep.txt"), ErrPinned)
	assert.ErrorIs(t, eng.Dehydrate(ctx, "dir/inner.txt"), ErrPinned, "file under a pinned folder")
	freed, skipped, err := eng.DehydrateAll(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, freed)
	assert.Equal(t, 2, skipped)
	for _, rel := range []string{"keep.txt", "dir/inner.txt"} {
		st, err := plat.Stat(localRoot, rel)
		require.NoError(t, err)
		assert.Greater(t, st.OnDisk, int64(0), "%s evicted", rel)
	}
}

// pcs P-07: two different edits with equal size and equal modtime (within
// the backend's precision) must not be "converged" without a content check.
// Found live by the five-device matrix: the local edit was never uploaded.
func TestEqualSizeAndTimeEditsAreNotConvergedBlindly(t *testing.T) {
	ctx := context.Background()
	f, err := fs.NewFs(ctx, ":memory:pcs-p07")
	require.NoError(t, err)
	t0 := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	putRemoteFile(t, f, "mixed.txt", []byte("seed-version"), t0)
	plat := newFakePlatform()
	localRoot := filepath.Join(t.TempDir(), "root")
	eng, err := newTestEngine(t, ":memory:pcs-p07", plat, f, localRoot, filepath.Join(t.TempDir(), "state"), nil)
	require.NoError(t, err)
	defer func() { _ = eng.Close() }()
	require.NoError(t, plat.EnsureRegistered(ctx, cfapi.Registration{Path: localRoot, RootID: "r1"}))
	require.NoError(t, eng.SyncOnce(ctx))
	require.NoError(t, eng.Hydrate(ctx, "mixed.txt"))

	t1 := t0.Add(time.Minute)
	plat.modifyLocal("mixed.txt", []byte("edit-local-E"), t1) // same size as the remote edit
	putRemoteFile(t, f, "mixed.txt", []byte("edit-cloud-A"), t1)
	require.NoError(t, eng.SyncOnce(ctx))
	require.NoError(t, eng.SyncOnce(ctx))

	// Both versions must reach the cloud (the losing one as a conflict copy);
	// a local edit that stays only on this device is a silent divergence.
	versions := map[string]bool{}
	entries, err := f.List(ctx, "")
	require.NoError(t, err)
	for _, de := range entries {
		if o, ok := de.(fs.Object); ok {
			rc, err := o.Open(ctx)
			require.NoError(t, err)
			b, _ := io.ReadAll(rc)
			rc.Close()
			versions[string(b)] = true
		}
	}
	assert.True(t, versions["edit-local-E"], "local edit never reached the cloud")
	assert.True(t, versions["edit-cloud-A"], "cloud edit lost")
}

func (p *fakePlatform) content(rel string) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fe, ok := p.entries[PathKey(rel)]; ok {
		return append([]byte(nil), fe.content...)
	}
	return nil
}
