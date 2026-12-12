package pairs

// Bisync work-dir repair (Phase 5 fault injection). bisync recovers from an
// interrupted or critically aborted run on its own (--recover) by validating
// and reusing the "-old" backup listings, but only when they exist and only
// when no stale lock file blocks it. These helpers keep that path open. They
// never touch the synced folders and never replace a listing with anything
// but rclone's own validated backup.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// listingHeader is the first line of every valid bisync listing (rclone
// cmd/bisync/listing.go ListingHeader).
const listingHeader = "# bisync listing v1 from"

// clearStaleLocks removes bisync lock files whose process no longer runs.
// Runs of one pair are serialized by the agent, so a lock whose PID is gone
// was left by a killed run (agent crash, kill, reboot). A live PID is left
// alone: bisync itself refuses to run, and the lock expires (--max-lock).
func (r *Runner) clearStaleLocks() {
	locks, _ := filepath.Glob(filepath.Join(r.WorkDir, "*.lck"))
	for _, l := range locks {
		b, err := os.ReadFile(l)
		if err != nil {
			continue
		}
		var data struct{ PID string }
		pid := 0
		if json.Unmarshal(b, &data) == nil && data.PID != "" {
			pid, _ = strconv.Atoi(data.PID)
		} else {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b))) // older format: bare PID
		}
		if pid > 0 && processRunning(uint32(pid)) {
			continue
		}
		if os.Remove(l) == nil {
			r.record("pair-lock-cleared", fmt.Sprintf("stale bisync lock from process %d", pid))
		}
	}
}

func processRunning(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if windows.GetExitCodeProcess(h, &code) != nil {
		return true // cannot tell: assume alive
	}
	return code == 259 // STILL_ACTIVE
}

func validListing(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	line, _ := bufio.NewReader(f).ReadString('\n')
	return strings.HasPrefix(line, listingHeader)
}

// quarantineDamagedListings moves damaged current listings aside so bisync's
// --recover path falls back to the validated "-old" backup. Returns false when
// no valid backup exists either: then only a fresh (lossless) init can help.
func (r *Runner) quarantineDamagedListings() (ok bool, damaged bool) {
	cur, _ := filepath.Glob(filepath.Join(r.WorkDir, "*.path[12].lst"))
	stamp := time.Now().Format("20060102-150405")
	for _, p := range cur {
		if validListing(p) {
			continue
		}
		damaged = true
		os.Rename(p, p+"-damaged-"+stamp)
		r.record("pair-listing-damaged", filepath.Base(p))
	}
	if !damaged {
		return true, false
	}
	olds, _ := filepath.Glob(filepath.Join(r.WorkDir, "*.path[12].lst-old"))
	valid := 0
	for _, p := range olds {
		if validListing(p) {
			valid++
		}
	}
	return valid == 2, true
}

// ensureBackupListings gives a fresh baseline its "-old" copies, which bisync
// otherwise only creates on the next successful run. Without them a critical
// abort right after init (for example a file locked by another program) would
// need a new init.
func (r *Runner) ensureBackupListings() {
	cur, _ := filepath.Glob(filepath.Join(r.WorkDir, "*.path[12].lst"))
	for _, p := range cur {
		if _, err := os.Stat(p + "-old"); err == nil || !validListing(p) {
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			os.WriteFile(p+"-old", b, 0o600)
		}
	}
}
