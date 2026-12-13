package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcloudsync/internal/release"
)

// fakeGitHub serves releases/latest plus its assets.
type fakeGitHub struct {
	srv      *httptest.Server
	manifest []byte
	sig      string
	setup    []byte
	tag      string
}

func newFakeGitHub(t *testing.T, seed []byte, ver string, setup []byte) *fakeGitHub {
	f := &fakeGitHub{setup: setup, tag: "v" + ver}
	sum := sha256.Sum256(setup)
	f.manifest, _ = json.Marshal(release.Manifest{Product: "Stratus", Version: ver,
		Setup: release.Asset{Name: "Stratus-Setup-" + ver + ".exe", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(setup))}})
	f.sig, _ = release.Sign(seed, f.manifest)
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		fmt.Fprintf(w, `{"tag_name":%q,"html_url":"https://example/rel","body":"notes","assets":[
			{"name":"manifest.json","browser_download_url":"%s/m","size":%d},
			{"name":"manifest.json.sig","browser_download_url":"%s/s","size":1},
			{"name":"Stratus-Setup-%s.exe","browser_download_url":"%s/setup","size":%d}]}`,
			f.tag, base, len(f.manifest), base, ver, base, len(setup))
	})
	mux.HandleFunc("/m", func(w http.ResponseWriter, r *http.Request) { w.Write(f.manifest) })
	mux.HandleFunc("/s", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(f.sig)) })
	mux.HandleFunc("/setup", func(w http.ResponseWriter, r *http.Request) { w.Write(f.setup) })
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func testUpdater(t *testing.T, f *fakeGitHub, keys ...string) *updater {
	t.Setenv("PCS_HOME", t.TempDir())
	u := newUpdater(journalRecorder{})
	u.api, u.keys, u.dir, u.rec = f.srv.URL+"/latest", keys, t.TempDir(), testRec(t)
	return u
}

func seed() []byte {
	b := make([]byte, 32)
	rand.Read(b)
	return b
}

func TestUpdateOffersOnlyNewerSignedReleases(t *testing.T) {
	k := seed()
	f := newFakeGitHub(t, k, "9.0.0", []byte("setup-bytes"))
	u := testUpdater(t, f, release.PublicKey(k))
	u.check(context.Background(), true)
	st := u.status()
	if a, _ := st["available"].(map[string]any); a == nil || a["version"] != "9.0.0" {
		t.Fatalf("newer signed release not offered: %v", st)
	}

	// Signed by a key this build does not trust.
	other := testUpdater(t, f, release.PublicKey(seed()))
	other.check(context.Background(), true)
	if st := other.status(); st["available"] != nil || !strings.Contains(fmt.Sprint(st["error"]), "refused") {
		t.Fatalf("untrusted release offered: %v", st)
	}

	// Manifest changed after signing.
	f.manifest = []byte(strings.Replace(string(f.manifest), "9.0.0", "9.0.1", 1))
	u.lastCheck = u.lastCheck.Add(-updateMinGap)
	u.check(context.Background(), true)
	if st := u.status(); st["available"] != nil {
		t.Fatalf("tampered manifest offered: %v", st)
	}
}

func TestUpdateIgnoresOlderRelease(t *testing.T) {
	k := seed()
	f := newFakeGitHub(t, k, "0.0.1", []byte("x"))
	u := testUpdater(t, f, release.PublicKey(k))
	u.check(context.Background(), true)
	if st := u.status(); st["available"] != nil || st["error"] != nil {
		t.Fatalf("older release: %v", st)
	}
}

func TestDownloadRejectsSetupThatDoesNotMatchManifest(t *testing.T) {
	k := seed()
	f := newFakeGitHub(t, k, "9.0.0", []byte("genuine setup"))
	u := testUpdater(t, f, release.PublicKey(k))
	u.check(context.Background(), true)
	if p, err := u.download(context.Background(), u.available, u.rel); err != nil {
		t.Fatalf("genuine download: %v", err)
	} else if b, _ := os.ReadFile(p); string(b) != "genuine setup" {
		t.Fatal("wrong content")
	}
	f.setup = []byte("evil setup!!!") // same length as the genuine one
	if _, err := u.download(context.Background(), u.available, u.rel); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("swapped setup accepted: %v", err)
	}
}

func TestUpdateInstallNeedsConfirmAndARelease(t *testing.T) {
	t.Setenv("PCS_HOME", t.TempDir())
	u := newUpdater(testRec(t))
	pm := &pairManager{state: map[string]*pairState{}}
	if _, err := u.install(context.Background(), json.RawMessage(`{}`), pm); err == nil {
		t.Fatal("unconfirmed install accepted")
	}
	if _, err := u.install(context.Background(), json.RawMessage(`{"confirm":true}`), pm); err == nil || !strings.Contains(err.Error(), "no update") {
		t.Fatalf("install without a release: %v", err)
	}
}

func testRec(t *testing.T) journalRecorder {
	lg := openLog("t.log")
	t.Cleanup(func() { lg.f.Close() })
	return journalRecorder{log: lg}
}

// Setup that fails before stopping the agent must not leave syncs paused.
func TestFailedHandoverResumesSyncs(t *testing.T) {
	k := seed()
	f := newFakeGitHub(t, k, "9.0.0", []byte("setup-bytes"))
	u := testUpdater(t, f, release.PublicKey(k))
	u.check(context.Background(), true)
	oldLimit, oldStart := handoverLimit, startSetup
	t.Cleanup(func() { handoverLimit, startSetup = oldLimit, oldStart })
	handoverLimit = 200 * time.Millisecond
	started := make(chan struct{})
	startSetup = func(string) error {
		// Setup refuses its payload and exits without touching the agent.
		b, _ := json.Marshal(map[string]any{"time": time.Now().Add(time.Millisecond), "version": "9.0.0", "ok": false,
			"error": "payload does not verify"})
		os.WriteFile(filepath.Join(home(), "update-result.json"), b, 0o600)
		close(started)
		return nil
	}
	pm := &pairManager{state: map[string]*pairState{}}
	if _, err := u.install(context.Background(), json.RawMessage(`{"confirm":true}`), pm); err != nil {
		t.Fatal(err)
	}
	<-started
	pm.mu.Lock()
	paused := pm.paused
	pm.mu.Unlock()
	if !paused {
		t.Fatal("syncs not paused during the handover")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		u.mu.Lock()
		inst := u.installing
		u.mu.Unlock()
		if inst == "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	pm.mu.Lock()
	paused = pm.paused
	pm.mu.Unlock()
	st := u.status()
	if paused || st["installing"] != nil {
		t.Fatalf("still paused/installing after a failed handover: paused=%v %v", paused, st)
	}
	if e := fmt.Sprint(st["error"]); !strings.Contains(e, "did not complete") || !strings.Contains(e, "payload does not verify") {
		t.Fatalf("failure not reported: %q", e)
	}
}

// A stale result from an earlier update is not reported as this one's cause.
func TestFailedHandoverIgnoresOldResult(t *testing.T) {
	k := seed()
	f := newFakeGitHub(t, k, "9.0.0", []byte("setup-bytes"))
	u := testUpdater(t, f, release.PublicKey(k))
	u.check(context.Background(), true)
	old, _ := json.Marshal(map[string]any{"time": time.Now().Add(-time.Hour), "ok": false, "error": "old failure"})
	os.WriteFile(filepath.Join(home(), "update-result.json"), old, 0o600)
	oldLimit, oldStart := handoverLimit, startSetup
	t.Cleanup(func() { handoverLimit, startSetup = oldLimit, oldStart })
	handoverLimit = 100 * time.Millisecond
	startSetup = func(string) error { return nil } // Setup hangs: never writes a result
	pm := &pairManager{state: map[string]*pairState{}}
	u.install(context.Background(), json.RawMessage(`{"confirm":true}`), pm)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && u.status()["installing"] != nil {
		time.Sleep(20 * time.Millisecond)
	}
	e := fmt.Sprint(u.status()["error"])
	if !strings.Contains(e, "did not take over") || strings.Contains(e, "old failure") {
		t.Fatalf("reason: %q", e)
	}
}
