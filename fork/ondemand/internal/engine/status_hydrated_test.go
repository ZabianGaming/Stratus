package engine

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/rclone/rclone/cmd/ondemand/internal/cfapi"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/object"
	"github.com/stretchr/testify/require"
)

// pcs P-11: status reports the bytes downloaded into placeholders since the
// engine started, so the agent's cache cleanup knows when to check (ADR-0022).
func TestHydratedBytesCountsCompletedHydrations(t *testing.T) {
	ctx := context.Background()
	memFs, err := fs.NewFs(ctx, ":memory:ondemand-hydrated-bytes")
	require.NoError(t, err)
	for name, n := range map[string]int{"a.bin": 300, "b.bin": 1000, "c.bin": 500} {
		_, err = memFs.Put(ctx, bytes.NewReader(bytes.Repeat([]byte("x"), n)), object.NewStaticObjectInfo(name, time.Now().UTC(), int64(n), true, nil, nil))
		require.NoError(t, err)
	}
	eng, err := newTestEngine(t, ":memory:ondemand-hydrated-bytes", newFakePlatform(), memFs,
		filepath.Join(t.TempDir(), "sync"), filepath.Join(t.TempDir(), "state"), nil)
	require.NoError(t, err)
	defer func() { _ = eng.Close() }()
	require.NoError(t, eng.SyncOnce(ctx))
	require.Zero(t, eng.Status().HydratedBytes)

	fetch := func(name string, transfer func(int64, []byte) error) error {
		entry, ok, err := eng.Store().FindByPath(name)
		require.NoError(t, err)
		require.True(t, ok)
		return eng.handleFetch(ctx, cfapi.FetchRequest{RelPath: entry.RelPath, Identity: entry.Identity,
			Size: entry.Size, Offset: 0, Length: entry.Size, Transfer: transfer})
	}
	ok := func(int64, []byte) error { return nil }
	require.NoError(t, fetch("a.bin", ok))
	require.NoError(t, fetch("b.bin", ok))
	require.Equal(t, int64(1300), eng.Status().HydratedBytes)

	// A transfer Windows refuses adds nothing.
	require.Error(t, fetch("c.bin", func(int64, []byte) error { return errors.New("refused") }))
	require.Equal(t, int64(1300), eng.Status().HydratedBytes)
}
