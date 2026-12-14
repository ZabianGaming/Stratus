package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"pcloudsync/internal/winfs"
)

// diskUse is how much space a sync's folder takes on this PC: downloaded files
// only, never cloud-only placeholders (ADR-0016). Measured in the background
// at low priority, because a large mirror takes seconds to walk.
type diskUse struct {
	Bytes   uint64    `json:"bytes"`
	Files   int       `json:"files"`
	Scanned time.Time `json:"scanned"`
}

type usageScanner struct {
	mu      sync.Mutex
	folders []string
	m       map[string]diskUse
	first   time.Duration
	every   time.Duration
}

func newUsageScanner(cfg settings) *usageScanner {
	u := &usageScanner{m: map[string]diskUse{}, first: 20 * time.Second, every: 30 * time.Minute}
	for _, r := range cfg.Roots {
		u.folders = append(u.folders, r.Local)
	}
	for _, p := range cfg.Pairs {
		u.folders = append(u.folders, p.Local)
	}
	return u
}

func (u *usageScanner) loop(ctx context.Context) {
	wait := u.first
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		for _, f := range u.folders {
			b, n, err := winfs.UsedBytes(f, func() bool { return ctx.Err() != nil })
			if err != nil || ctx.Err() != nil {
				continue
			}
			u.mu.Lock()
			u.m[strings.ToLower(f)] = diskUse{Bytes: b, Files: n, Scanned: time.Now()}
			u.mu.Unlock()
		}
		wait = u.every
	}
}

// get returns the last measurement, or nil before the first one.
func (u *usageScanner) get(folder string) *diskUse {
	u.mu.Lock()
	defer u.mu.Unlock()
	if x, ok := u.m[strings.ToLower(folder)]; ok {
		return &x
	}
	return nil
}
