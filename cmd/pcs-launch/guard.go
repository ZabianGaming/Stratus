package main

import (
	"path/filepath"
	"strings"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/single"
)

// Another copy of Stratus (an installed version, or a development build in
// another folder) may already run on the same data. Starting this one would
// not sync twice (the single-instance locks prevent that), but its dashboard
// would silently attach to the other copy's agent. Instead Stratus.exe says
// which copy is running and stops. Copies on separate data (PCS_HOME) are not
// affected.

// otherCopy returns the folder of a Stratus that is running on this data from
// outside root (this launcher's folder), or "".
func otherCopy(root string) string {
	var running []string
	for _, k := range []struct{ kind, lock string }{{"keeper", "pcs-keeper"}, {"tray", "pcs-tray"}} {
		if single.Held(k.lock + agentpath.Suffix()) {
			running = append(running, agentpath.Running(k.kind))
		}
	}
	return foreign(root, running)
}

// foreign returns the folder of the first program not inside root. An unknown
// program ("": a copy older than this check, which records nothing) is not
// reported: the launch goes ahead as before.
func foreign(root string, programs []string) string {
	r := strings.ToLower(filepath.Clean(root)) + `\`
	for _, p := range programs {
		if p == "" {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(filepath.Clean(p)), r) {
			return filepath.Dir(p)
		}
	}
	return ""
}

func otherCopyMessage(dir string) string {
	return "Stratus is already running on this PC, from another folder:\n\n" + dir +
		"\n\nOnly one copy can run at a time. Quit that copy first (its tray icon → Quit Stratus), then open this one again."
}
