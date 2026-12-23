// Package cache decides which downloaded Cloud Files files to free to keep
// them under the user's cache limit (ADR-0022). It only plans; the agent
// frees through the engine, which refuses pinned, open and unsaved files.
package cache

import (
	"sort"
	"time"
)

// High and Low are percentages of the limit: a check frees files only when
// the downloaded bytes are above High, and frees down to at most Low.
const High, Low = 95, 90

// File is a downloaded, unpinned file that may be freed.
type File struct {
	Root, Rel  string // sync name and path inside it (forward slashes)
	Size       int64
	LastAccess time.Time
}

// Usage is what a scan found in one or more Cloud Files folders.
type Usage struct {
	Downloaded int64  // unpinned downloaded bytes (counted against the limit)
	Pinned     int64  // "Always keep" bytes (never freed, not counted)
	Files      []File // the unpinned downloaded files
}

// Order returns the files in the order they are freed: oldest last access
// first, ties larger first.
func Order(files []File) []File {
	sorted := append([]File(nil), files...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].LastAccess.Equal(sorted[j].LastAccess) {
			return sorted[i].LastAccess.Before(sorted[j].LastAccess)
		}
		return sorted[i].Size > sorted[j].Size
	})
	return sorted
}

// Plan returns the files to free, oldest last access first (ties: larger
// first), until downloaded minus their sizes is at or below Low% of limit.
// need reports whether downloaded is above High% of limit; free may then be
// short or empty when there is too little to free.
func Plan(files []File, downloaded, limit int64) (free []File, need bool) {
	if downloaded*100 <= limit*High {
		return nil, false
	}
	target := limit * Low / 100
	for _, f := range Order(files) {
		if downloaded <= target {
			break
		}
		free = append(free, f)
		downloaded -= f.Size
	}
	return free, true
}
