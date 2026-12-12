package pairs

// Dependency canary (ADR-0013): sync history written by one rclone version
// must be continued by the other, in both directions: upgrading must not need
// a new first sync, and rolling Stratus back must not either.
//
//	PCS_RCLONE_OLD=<pinned rclone.exe> PCS_RCLONE_NEW=<candidate rclone.exe> go test -run TestBaselineContinuity ./internal/pairs

import (
	"os"
	"testing"
)

func TestBaselineContinuityAcrossRcloneVersions(t *testing.T) {
	oldBin, newBin := os.Getenv("PCS_RCLONE_OLD"), os.Getenv("PCS_RCLONE_NEW")
	if oldBin == "" || newBin == "" {
		t.Skip("set PCS_RCLONE_OLD and PCS_RCLONE_NEW")
	}
	for _, dir := range []struct{ name, first, second string }{
		{"upgrade", oldBin, newBin}, {"rollback", newBin, oldBin},
	} {
		t.Run(dir.name, func(t *testing.T) {
			g := newRig(t, TwoWay, "")
			g.r.Rclone = dir.first
			initPair(t, g, 10)
			put(t, g.local, "f01.txt", "edited before switch")
			if res := g.run(Run); res.Outcome != OK {
				t.Fatalf("run with first version: %+v", res)
			}
			g.r.Rclone = dir.second
			put(t, g.local, "f02.txt", "edited after switch")
			put(t, g.remote, "f03.txt", "cloud edit after switch")
			os.Remove(g.local + `\f04.txt`)
			res := g.run(Run)
			if res.Outcome != OK {
				t.Fatalf("history from the other version was not continued: %s %s", res.Outcome, res.Detail)
			}
			if get(g.remote, "f02.txt") != "edited after switch" || get(g.local, "f03.txt") != "cloud edit after switch" ||
				get(g.remote, "f04.txt") != "<missing>" || get(g.remote, "f01.txt") != "edited before switch" {
				t.Fatal("changes were not exchanged after switching versions")
			}
		})
	}
}
