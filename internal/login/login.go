// Package login runs pCloud sign-in (OAuth) with rclone (Phase 4). The agent
// starts `rclone authorize pcloud` with automatic browser opening disabled,
// hands the local sign-in link to the dashboard, which opens it in the user's
// browser, and receives the token plus pCloud's region hostname. The token is
// returned in memory only; the caller stores it encrypted (internal/creds).
package login

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

var (
	urlRe  = regexp.MustCompile(`following link: (http://127\.0\.0\.1:53682/auth\?state=[A-Za-z0-9_\-]+)`)
	hostRe = regexp.MustCompile(`^([a-z0-9-]+\.)*pcloud\.com$`)
)

func parseURL(line string) string {
	if m := urlRe.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return ""
}

// parseResult decodes rclone's config blob printed between "--->" and "<---End paste".
func parseResult(out string) (map[string]string, error) {
	i := strings.Index(out, "--->")
	j := strings.Index(out, "<---End paste")
	if i < 0 || j < i {
		return nil, errors.New("login: rclone did not return a result")
	}
	blob := strings.Join(strings.Fields(out[i+4:j]), "")
	raw, err := base64.RawStdEncoding.DecodeString(blob)
	if err != nil {
		return nil, fmt.Errorf("login: bad result: %w", err)
	}
	kv := map[string]string{}
	if err := json.Unmarshal(raw, &kv); err != nil {
		return nil, fmt.Errorf("login: bad result: %w", err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if json.Unmarshal([]byte(kv["token"]), &tok) != nil || tok.AccessToken == "" {
		return nil, errors.New("login: no access token returned")
	}
	if h := kv["hostname"]; h != "" && !hostRe.MatchString(h) {
		return nil, fmt.Errorf("login: unexpected API host %q", h)
	}
	return kv, nil
}

type Session struct {
	URL    string
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	result map[string]string
	err    error
}

// Start launches the sign-in and returns once rclone printed the local link.
func Start(ctx context.Context, rclone string) (*Session, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	cmd := exec.CommandContext(ctx, rclone, "authorize", "pcloud", "e30", "--auth-no-open-browser", "--color", "NEVER")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	s := &Session{cancel: cancel, done: make(chan struct{})}
	urlCh := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if u := parseURL(sc.Text()); u != "" {
				select {
				case urlCh <- u:
				default:
				}
			}
		}
	}()
	var out strings.Builder
	var outMu sync.Mutex
	outDone := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			outMu.Lock()
			out.WriteString(sc.Text() + "\n")
			outMu.Unlock()
		}
		close(outDone)
	}()
	go func() {
		werr := cmd.Wait()
		<-outDone
		outMu.Lock()
		text := out.String()
		outMu.Unlock()
		s.mu.Lock()
		if werr != nil {
			s.err = fmt.Errorf("login: sign-in did not complete: %w", werr)
		} else {
			s.result, s.err = parseResult(text)
		}
		s.mu.Unlock()
		cancel()
		close(s.done)
	}()
	select {
	case s.URL = <-urlCh:
		return s, nil
	case <-s.done:
		return nil, s.err
	case <-time.After(20 * time.Second):
		cancel()
		return nil, errors.New("login: rclone did not start the sign-in (is port 53682 in use?)")
	}
}

func (s *Session) Cancel() { s.cancel() }

// Done reports whether the session finished (successfully or not).
func (s *Session) Done() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Wait returns the remote settings (type, token, hostname) on success.
func (s *Session) Wait() (map[string]string, error) {
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	kv := map[string]string{"type": "pcloud", "token": s.result["token"]}
	if h := s.result["hostname"]; h != "" {
		kv["hostname"] = h
	}
	return kv, nil
}
