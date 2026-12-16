package diag

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	in := `token = {"access_token":"SECRET123","token_type":"bearer"}
Authorization: Bearer abc.DEF-ghi
RCLONE_RC_PASS=hunter2 --rc-pass hunter3
path C:\Users\alice\Documents\x and c:\users\ALICE\y`
	in += `
{"refresh_token": "REFRESH9", "client_secret":"CS77"}
GET http://127.0.0.1:53682/?state=ST44&code=CODE55 and https://api.pcloud.com/x?auth=AUTH66&access_token=AT88
rc user pcs pass=RP99
{"email":"drew.k+pc@mail.example.co"}`
	out := Redact(in, `C:\Users\alice`, "alice")
	for _, bad := range []string{"SECRET123", "abc.DEF-ghi", "hunter2", "hunter3", "alice", "ALICE",
		"REFRESH9", "CS77", "ST44", "CODE55", "AUTH66", "AT88", "RP99", "drew.k", "mail.example"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q survived redaction:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, `%USERPROFILE%\Documents\x`) {
		t.Errorf("profile path not normalized:\n%s", out)
	}
}

func TestBundleExcludesCredentialsAndRedacts(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, "logs"), 0o700)
	os.MkdirAll(filepath.Join(home, "creds"), 0o700)
	os.WriteFile(filepath.Join(home, "logs", "agent.log"), []byte("ok line\nBearer LEAKED-TOKEN\n"), 0o600)
	os.WriteFile(filepath.Join(home, "creds", "rclone.conf"), []byte("encrypted"), 0o600)
	os.WriteFile(filepath.Join(home, "settings.json"), []byte(`{"remote":"pcs"}`), 0o600)
	out := filepath.Join(t.TempDir(), "d.zip")
	err := Bundle(out, Sources{Home: home, Extra: map[string][]byte{"status.json": []byte(`{"auth":"connected"}`)},
		Profile: `C:\Users\alice`, User: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		names[f.Name] = string(b)
	}
	for n, body := range names {
		if strings.Contains(n, "creds") || strings.Contains(body, "LEAKED-TOKEN") {
			t.Errorf("bundle leaks %s", n)
		}
	}
	for _, want := range []string{"logs/agent.log", "settings.json", "status.json", "environment.txt"} {
		if _, ok := names[want]; !ok {
			t.Errorf("bundle lacks %s (has %v)", want, keys(names))
		}
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
