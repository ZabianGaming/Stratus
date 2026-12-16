// Package diag builds a redacted diagnostics bundle (Phase 4) for the owner to
// inspect or share: logs (tails), recent events, status, settings and
// environment. The credentials folder is never read. Tokens, passwords, email
// addresses and the Windows user name are scrubbed even though the agent
// never logs them.
package diag

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var secretPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`"(access_token|refresh_token|id_token|client_secret|code)"\s*:\s*"[^"]*"`), `"$1":"<redacted>"`},
	// Query parameters: OAuth redirects (code, state) and token-in-URL APIs.
	{regexp.MustCompile(`(?i)([?&](?:access_token|refresh_token|auth|code|state|client_secret)=)[^&\s"']+`), `${1}<redacted>`},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=\-]+`), `Bearer <redacted>`},
	{regexp.MustCompile(`(?i)(token\s*=\s*)\{.*\}`), `${1}<redacted>`},
	{regexp.MustCompile(`(?i)(RCLONE_(?:RC_PASS|CONFIG_PASS)=)\S+`), `${1}<redacted>`},
	{regexp.MustCompile(`(?i)(--rc-pass\s+)\S+`), `${1}<redacted>`},
	{regexp.MustCompile(`(?i)("?(?:password|pass|secret)"?\s*[:=]\s*)"?[^\s",}]+"?`), `${1}<redacted>`},
	// Email addresses (the pCloud account's, shown on the Account page).
	{regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`), `<email>`},
}

// Redact scrubs secrets, the profile path and the user name.
func Redact(s, profile, user string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	if profile != "" {
		s = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(profile)).ReplaceAllString(s, `%USERPROFILE%`)
	}
	if len(user) >= 3 {
		s = regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(user)+`\b`).ReplaceAllString(s, `<user>`)
	}
	return s
}

type Sources struct {
	Home    string            // agent home (logs/, settings.json); creds/ is skipped
	Extra   map[string][]byte // e.g. status.json, journal.json produced by the agent
	Profile string
	User    string
	Info    map[string]string // versions and environment facts
}

const tailBytes = 2 << 20

func tail(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Size() > tailBytes {
		f.Seek(-tailBytes, io.SeekEnd)
	}
	return io.ReadAll(f)
}

// Bundle writes the zip to out.
func Bundle(out string, src Sources) error {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	add := func(name string, b []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write([]byte(Redact(string(b), src.Profile, src.User)))
		return err
	}
	var werr error
	logs, _ := filepath.Glob(filepath.Join(src.Home, "logs", "*"))
	for _, p := range logs {
		if b, err := tail(p); err == nil {
			werr = firstErr(werr, add("logs/"+filepath.Base(p), b))
		}
	}
	if b, err := os.ReadFile(filepath.Join(src.Home, "settings.json")); err == nil {
		werr = firstErr(werr, add("settings.json", b))
	}
	for name, b := range src.Extra {
		werr = firstErr(werr, add(name, b))
	}
	var env strings.Builder
	fmt.Fprintf(&env, "created: %s\ngo: %s %s/%s\n", time.Now().Format(time.RFC3339), runtime.Version(), runtime.GOOS, runtime.GOARCH)
	for k, v := range src.Info {
		fmt.Fprintf(&env, "%s: %s\n", k, v)
	}
	werr = firstErr(werr, add("environment.txt", []byte(env.String())))
	werr = firstErr(werr, zw.Close())
	werr = firstErr(werr, f.Close())
	if werr != nil {
		os.Remove(out)
	}
	return werr
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}
