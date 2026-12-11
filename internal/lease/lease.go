// Package lease serializes writers that share a remote tree across devices
// (ADR-0008). pCloud's createfolder is atomic (25/25 live trials, one winner),
// so holding the folder <root>/.pcs/leases/<tree> is the lock.
//
// Holder metadata is a child folder "h_<device>_<nonce>_<expiresUnix>" so it
// can be read with one listing and renewed atomically with renamefolder.
// Expiry is computed from pCloud's own clock (HTTP Date header), never the
// local clock, so clock skew between PCs cannot break a live lease.
//
// Failure behavior:
//   - A lease is broken only when server time is past expiry + margin. It is
//     deleted by folder id, so a breaker can never delete a newer lease.
//   - A holder whose marker vanished, or that cannot renew for a full TTL,
//     reports Lost(); the caller must stop writing.
//   - If a createfolder response is lost in transit the caller does not
//     assume it holds the lease; the orphan expires after TTL + margin.
package lease

import (
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/pcloudapi"
)

type Recorder interface {
	Record(kind, subject, detail string)
}

type nopRecorder struct{}

func (nopRecorder) Record(string, string, string) {}

type Manager struct {
	API    *pcloudapi.Client
	Root   uint64 // folder that holds ".pcs" (account root 0 in production, sandbox in tests)
	Device string
	TTL    time.Duration // default 10 min
	Margin time.Duration // default 2 min
	Poll   time.Duration // default 5 s, jittered
	Log    Recorder

	mu   sync.Mutex
	dirC uint64
}

func (m *Manager) ttl() time.Duration    { return orDefault(m.TTL, 10*time.Minute) }
func (m *Manager) margin() time.Duration { return orDefault(m.Margin, 2*time.Minute) }
func (m *Manager) poll() time.Duration   { return orDefault(m.Poll, 5*time.Second) }
func (m *Manager) log() Recorder {
	if m.Log == nil {
		return nopRecorder{}
	}
	return m.Log
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// sanitize keeps [a-z0-9-] so names never contain separators or dots.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 60 {
		out = out[:60]
	}
	if out == "" {
		out = "x"
	}
	return out
}

func (m *Manager) leasesDir(ctx context.Context) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dirC != 0 {
		return m.dirC, nil
	}
	pcs, err := m.API.EnsureFolder(ctx, m.Root, ".pcs")
	if err != nil {
		return 0, err
	}
	l, err := m.API.EnsureFolder(ctx, pcs.ID, "leases")
	if err != nil {
		return 0, err
	}
	m.dirC = l.ID
	return l.ID, nil
}

func markerName(device, nonce string, expires time.Time) string {
	return fmt.Sprintf("h_%s_%s_%d", sanitize(device), nonce, expires.Unix())
}

func markerExpiry(name string) (time.Time, bool) {
	parts := strings.Split(name, "_")
	if len(parts) != 4 || parts[0] != "h" {
		return time.Time{}, false
	}
	n, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(n, 0), true
}

func (m *Manager) sleep(ctx context.Context) error {
	d := time.Duration(float64(m.poll()) * (0.5 + rand.Float64()))
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// inspect returns the current lease folder id and whether it is stale.
func (m *Manager) inspect(ctx context.Context, dir uint64, tree string) (id uint64, stale bool, err error) {
	parent, err := m.API.ListFolder(ctx, dir)
	if err != nil {
		return 0, false, err
	}
	var lf *pcloudapi.Folder
	for i := range parent.Contents {
		if parent.Contents[i].Name == tree && parent.Contents[i].IsFolder {
			lf = &parent.Contents[i]
		}
	}
	if lf == nil {
		return 0, false, nil // released in the meantime
	}
	inner, err := m.API.ListFolder(ctx, lf.ID)
	if err != nil {
		if pcloudapi.IsNotFound(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	expiry := lf.CreatedTime().Add(m.ttl())
	for _, c := range inner.Contents {
		if e, ok := markerExpiry(c.Name); ok && e.After(expiry) {
			expiry = e
		}
	}
	return lf.ID, inner.ServerTime.After(expiry.Add(m.margin())), nil
}

// Acquire blocks until the lease for tree is held or ctx ends.
func (m *Manager) Acquire(ctx context.Context, tree string) (*Lease, error) {
	tree = sanitize(tree)
	dir, err := m.leasesDir(ctx)
	if err != nil {
		return nil, err
	}
	for {
		f, err := m.API.CreateFolder(ctx, dir, tree)
		if err == nil {
			return m.claim(ctx, tree, f)
		}
		var ae *pcloudapi.APIError
		if errors.As(err, &ae) && !pcloudapi.IsExists(err) {
			return nil, err // auth, quota or other API errors: never spin on them
		}
		if pcloudapi.IsExists(err) {
			id, stale, ierr := m.inspect(ctx, dir, tree)
			if ierr == nil && stale {
				m.log().Record("lease-break", tree, fmt.Sprintf("stale lease folder %d", id))
				if derr := m.API.DeleteFolderRecursive(ctx, id); derr == nil || pcloudapi.IsNotFound(derr) {
					continue
				}
			}
		}
		if err := m.sleep(ctx); err != nil {
			return nil, err
		}
	}
}

func (m *Manager) claim(ctx context.Context, tree string, f pcloudapi.Folder) (*Lease, error) {
	var nb [6]byte
	cryptoRand(nb[:])
	l := &Lease{m: m, tree: tree, ID: f.ID, nonce: hex.EncodeToString(nb[:]), lost: make(chan struct{}),
		stop: make(chan struct{})}
	mk, err := m.API.CreateFolder(ctx, f.ID, markerName(m.Device, l.nonce, f.ServerTime.Add(m.ttl())))
	if err != nil {
		// Without a marker the lease still expires from its creation time.
		m.API.DeleteFolderRecursive(context.WithoutCancel(ctx), f.ID)
		return nil, fmt.Errorf("lease: write holder marker: %w", err)
	}
	l.marker, l.renewed = mk.ID, time.Now()
	m.log().Record("lease-acquire", tree, strconv.FormatUint(f.ID, 10))
	go l.renewLoop()
	return l, nil
}

var cryptoRand = func(b []byte) { _, _ = crand.Read(b) }

type Lease struct {
	m        *Manager
	tree     string
	ID       uint64
	nonce    string
	marker   uint64
	mu       sync.Mutex
	renewed  time.Time
	lost     chan struct{}
	lostOnce sync.Once
	stop     chan struct{}
	stopOnce sync.Once
}

// Lost is closed when the lease can no longer be trusted.
func (l *Lease) Lost() <-chan struct{} { return l.lost }

func (l *Lease) markLost(why string) {
	l.lostOnce.Do(func() {
		l.m.log().Record("lease-lost", l.tree, why)
		close(l.lost)
	})
}

func (l *Lease) stopRenew() { l.stopOnce.Do(func() { close(l.stop) }) }

// Renew pushes the expiry to server time + TTL.
func (l *Lease) Renew(ctx context.Context) error {
	srv, err := l.m.API.ListFolder(ctx, l.ID)
	if err == nil {
		_, err = l.m.API.RenameFolder(ctx, l.marker, markerName(l.m.Device, l.nonce, srv.ServerTime.Add(l.m.ttl())))
	}
	if err != nil {
		if pcloudapi.IsNotFound(err) {
			l.markLost("lease folder or marker no longer exists")
		}
		return err
	}
	l.mu.Lock()
	l.renewed = time.Now()
	l.mu.Unlock()
	return nil
}

func (l *Lease) renewLoop() {
	t := time.NewTicker(l.m.ttl() / 3)
	defer t.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-l.lost:
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(context.Background(), l.m.ttl()/3)
			err := l.Renew(ctx)
			cancel()
			l.mu.Lock()
			since := time.Since(l.renewed)
			l.mu.Unlock()
			if err != nil && since >= l.m.ttl() {
				l.markLost("could not renew for a full TTL")
				return
			}
		}
	}
}

// Release stops renewal and deletes the lease folder by id. Deleting an
// already-broken lease is not an error.
func (l *Lease) Release(ctx context.Context) error {
	l.stopRenew()
	err := l.m.API.DeleteFolderRecursive(ctx, l.ID)
	if err != nil && !pcloudapi.IsNotFound(err) {
		return err
	}
	l.m.log().Record("lease-release", l.tree, strconv.FormatUint(l.ID, 10))
	return nil
}
