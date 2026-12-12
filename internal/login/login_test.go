package login

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseURL(t *testing.T) {
	line := "2026/12/11 22:10:00 NOTICE: Please go to the following link: http://127.0.0.1:53682/auth?state=Ab-9_x"
	if u := parseURL(line); u != "http://127.0.0.1:53682/auth?state=Ab-9_x" {
		t.Fatalf("got %q", u)
	}
	if parseURL("Please go to the following link: https://evil.example/") != "" {
		t.Fatal("accepted a non-local link")
	}
}

func TestParseResult(t *testing.T) {
	blob, _ := json.Marshal(map[string]string{"token": `{"access_token":"T","token_type":"bearer"}`, "hostname": "eapi.pcloud.com"})
	out := "Paste the following into your remote machine --->\n" + base64.RawStdEncoding.EncodeToString(blob) + "\n<---End paste\n"
	kv, err := parseResult(out)
	if err != nil {
		t.Fatal(err)
	}
	if kv["hostname"] != "eapi.pcloud.com" || !strings.Contains(kv["token"], `"access_token":"T"`) {
		t.Fatalf("got %v", kv)
	}
	if _, err := parseResult("no result here"); err == nil {
		t.Fatal("missing result accepted")
	}
	bad, _ := json.Marshal(map[string]string{"hostname": "evil.example.com", "token": `{"access_token":"T"}`})
	if _, err := parseResult("--->\n" + base64.RawStdEncoding.EncodeToString(bad) + "\n<---End paste"); err == nil {
		t.Fatal("non-pCloud hostname accepted")
	}
}

// Starts the real rclone authorize flow (no browser, no network: it only
// starts rclone's local callback server), reads the link, then cancels.
func TestStartGivesLocalLinkAndCancels(t *testing.T) {
	bin, _ := filepath.Abs("../../.poc-fixtures/bin/rclone.exe")
	if _, err := os.Stat(bin); err != nil {
		t.Skip("rclone not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s, err := Start(ctx, bin)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.URL, "http://127.0.0.1:53682/auth?state=") {
		t.Fatalf("link %q", s.URL)
	}
	s.Cancel()
	if _, err := s.Wait(); err == nil {
		t.Fatal("cancelled login reported success")
	}
}
