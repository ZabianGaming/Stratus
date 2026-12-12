package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSettingsSaveCannotChangeProgramsOrLeaseEndpoint(t *testing.T) {
	h := t.TempDir()
	t.Setenv("PCS_HOME", h)
	os.WriteFile(filepath.Join(h, "settings.json"), []byte(`{"remote":"pcs","engine":"none"}`), 0o600)
	for _, body := range []string{
		`{"remote":"pcs","engine":"none","rclone":"C:/evil.exe"}`,
		`{"remote":"pcs","engine":"C:/evil.exe"}`,
		`{"remote":"pcs","engine":"none","lease_api_url":"https://attacker.example"}`,
	} {
		_, err := settingsSave(json.RawMessage(body), journalRecorder{}, func() {})
		if err == nil || !strings.Contains(err.Error(), "editing settings.json") {
			t.Errorf("%s: got %v", body, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(h, "settings.json")); string(b) != `{"remote":"pcs","engine":"none"}` {
		t.Fatalf("settings changed: %s", b)
	}
	if err := lockedFieldsUnchanged(settings{Remote: "pcs", Engine: "none"}); err != nil {
		t.Fatalf("unchanged locked fields rejected: %v", err)
	}
}
