package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"pcloudsync/internal/release"
)

// Updates (ADR-0013): the agent checks GitHub Releases at most every 6 hours,
// accepts a release only if its manifest is signed by a trusted key and newer
// than this build, and installs only when the owner asks (dashboard, confirmed).
// Installing drains first: no new sync runs, running ones finish (15 min max),
// then the verified Setup runs outside the agent's job with --update.

const (
	releasesAPI      = "https://api.github.com/repos/ZabianGaming/Stratus/releases/latest"
	updateEvery      = 6 * time.Hour
	updateMinGap     = time.Minute // owner "check now" clicks
	drainLimit       = 15 * time.Minute
	maxManifestBytes = 64 << 10
	maxSetupBytes    = 512 << 20
)

// handoverLimit is how long Setup may take to stop this agent. If the agent is
// still running after that, Setup failed before the switch: syncs resume and
// the dashboard shows the failure (variables for tests).
var (
	handoverLimit = 10 * time.Minute
	startSetup    = func(path string) error {
		cmd := exec.Command(path, "--update")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true,
			// detached, own group, outside the agent's job: it must outlive this agent.
			CreationFlags: 0x00000008 | 0x00000200 | 0x01000000}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
)

type ghRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
		Size int64  `json:"size"`
	} `json:"assets"`
}

func (r *ghRelease) asset(name string) (string, int64) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL, a.Size
		}
	}
	return "", 0
}

type updater struct {
	client *http.Client
	api    string
	keys   []string
	dir    string // download folder
	rec    journalRecorder

	mu         sync.Mutex
	lastCheck  time.Time
	checkErr   string
	available  *release.Manifest
	rel        *ghRelease
	installing string
}

func newUpdater(rec journalRecorder) *updater {
	return &updater{client: &http.Client{Timeout: 60 * time.Second}, api: releasesAPI, keys: release.TrustedKeys,
		dir: filepath.Join(home(), "updates"), rec: rec}
}

func (u *updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Stratus-updater")
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNoRelease
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: response too large", url)
	}
	return b, err
}

var errNoRelease = errors.New("no release published yet")

// check looks for a newer signed release. force skips the 6-hour cache but
// still keeps owner clicks a minute apart.
func (u *updater) check(ctx context.Context, force bool) {
	u.mu.Lock()
	gap := updateEvery
	if force {
		gap = updateMinGap
	}
	if time.Since(u.lastCheck) < gap || u.installing != "" {
		u.mu.Unlock()
		return
	}
	u.lastCheck = time.Now()
	u.mu.Unlock()

	m, rel, err := u.fetch(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.checkErr = ""
	switch {
	case errors.Is(err, errNoRelease):
		u.available, u.rel = nil, nil
	case err != nil:
		// Never keep offering a release that no longer verifies.
		u.checkErr, u.available, u.rel = err.Error(), nil, nil
		u.rec.Record("update-check-failed", "", err.Error())
	case release.Newer(m.Version, version):
		if u.available == nil || u.available.Version != m.Version {
			u.rec.Record("update-available", m.Version, rel.HTMLURL)
		}
		u.available, u.rel = m, rel
	default:
		u.available, u.rel = nil, nil
	}
}

func (u *updater) fetch(ctx context.Context) (*release.Manifest, *ghRelease, error) {
	b, err := u.get(ctx, u.api, 1<<20)
	if err != nil {
		return nil, nil, err
	}
	var rel ghRelease
	if err := json.Unmarshal(b, &rel); err != nil {
		return nil, nil, fmt.Errorf("release list: %w", err)
	}
	mURL, _ := rel.asset("manifest.json")
	sURL, _ := rel.asset("manifest.json.sig")
	if mURL == "" || sURL == "" {
		return nil, nil, fmt.Errorf("release %s has no signed manifest", rel.TagName)
	}
	data, err := u.get(ctx, mURL, maxManifestBytes)
	if err != nil {
		return nil, nil, err
	}
	sig, err := u.get(ctx, sURL, 1024)
	if err != nil {
		return nil, nil, err
	}
	m, err := release.Verify(data, string(sig), u.keys)
	if err != nil {
		return nil, nil, fmt.Errorf("release %s refused: %w", rel.TagName, err)
	}
	if url, size := rel.asset(m.Setup.Name); url == "" || size != m.Setup.Size {
		return nil, nil, fmt.Errorf("release %s: setup file missing or wrong size", rel.TagName)
	}
	return m, &rel, nil
}

// loop checks shortly after start and then every 6 hours.
func (u *updater) loop(ctx context.Context) {
	if !sleepCtx(ctx, 2*time.Minute) {
		return
	}
	for {
		u.check(ctx, false)
		if !sleepCtx(ctx, updateEvery) {
			return
		}
	}
}

// lastResult reads what the last Setup run reported (written by stratus-setup).
func lastUpdateResult() map[string]any {
	b, err := os.ReadFile(filepath.Join(home(), "update-result.json"))
	if err != nil {
		return nil
	}
	var r map[string]any
	if json.Unmarshal(b, &r) != nil {
		return nil
	}
	return r
}

func (u *updater) status() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]any{"current": version}
	if !u.lastCheck.IsZero() {
		out["checked"] = u.lastCheck.Format(time.RFC3339)
	}
	if u.checkErr != "" {
		out["error"] = u.checkErr
	}
	if u.available != nil {
		notes := u.rel.Body
		if len(notes) > 4000 {
			notes = notes[:4000] + "…"
		}
		out["available"] = map[string]any{"version": u.available.Version, "url": u.rel.HTMLURL, "notes": notes,
			"size": u.available.Setup.Size}
	}
	if u.installing != "" {
		out["installing"] = u.installing
	}
	if r := lastUpdateResult(); r != nil {
		out["last_result"] = r
	}
	return out
}

// download fetches the setup and checks it against the signed manifest.
func (u *updater) download(ctx context.Context, m *release.Manifest, rel *ghRelease) (string, error) {
	url, _ := rel.asset(m.Setup.Name)
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	if strings.ContainsAny(m.Setup.Name, `\/:`) {
		return "", errors.New("bad setup file name")
	}
	dst := filepath.Join(u.dir, m.Setup.Name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Stratus-updater")
	client := &http.Client{Timeout: 30 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(dst+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxSetupBytes))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst + ".part")
		return "", err
	}
	if n != m.Setup.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), m.Setup.SHA256) {
		os.Remove(dst + ".part")
		return "", errors.New("downloaded setup does not match the signed release; nothing was installed")
	}
	os.Remove(dst)
	return dst, os.Rename(dst+".part", dst)
}

// install downloads, drains and hands over to Setup. It returns once Setup is
// started; Setup then stops this agent and starts the new version (or switches
// back if the new one fails).
func (u *updater) install(ctx context.Context, raw json.RawMessage, pm *pairManager) (any, error) {
	var req struct {
		Confirm bool `json:"confirm"`
	}
	json.Unmarshal(raw, &req)
	if !req.Confirm {
		return nil, errors.New(`update-install needs {"confirm":true}`)
	}
	u.mu.Lock()
	m, rel := u.available, u.rel
	if m == nil {
		u.mu.Unlock()
		return nil, errors.New("no update available")
	}
	if u.installing != "" {
		u.mu.Unlock()
		return nil, errors.New("an update is already being installed")
	}
	u.installing = m.Version
	u.mu.Unlock()
	done := func(err error) {
		u.mu.Lock()
		u.installing = ""
		u.mu.Unlock()
		pm.pause(false)
		u.rec.Record("update-failed", m.Version, err.Error())
	}
	u.rec.Record("update-start", m.Version, "")
	go func() {
		setup, err := u.download(ctx, m, rel)
		if err != nil {
			done(err)
			return
		}
		pm.pause(true)
		deadline := time.Now().Add(drainLimit)
		for pm.running() && time.Now().Before(deadline) {
			if !sleepCtx(ctx, 2*time.Second) {
				done(ctx.Err())
				return
			}
		}
		u.rec.Record("update-handover", m.Version, setup)
		started := time.Now()
		if err := startSetup(setup); err != nil {
			done(err)
			return
		}
		// Normally Setup stops this agent within seconds and this never fires.
		if !sleepCtx(ctx, handoverLimit) {
			return
		}
		reason := "Setup did not take over within " + handoverLimit.String()
		if r := lastUpdateResult(); r != nil {
			if t, _ := time.Parse(time.RFC3339Nano, fmt.Sprint(r["time"])); !t.Before(started) {
				if e, _ := r["error"].(string); e != "" {
					reason = e
				}
			}
		}
		err = fmt.Errorf("update to %s did not complete: %s; this version keeps running", m.Version, reason)
		done(err)
		u.mu.Lock()
		u.checkErr = err.Error()
		u.mu.Unlock()
	}()
	return map[string]string{"installing": m.Version}, nil
}
