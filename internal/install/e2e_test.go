package install

// Real-binary install lifecycle (opt-in): the payloads built by
// scripts/build-release.sh are installed into a throwaway root with a
// throwaway agent home, so the owner's installation and agent are untouched.
//
//	bash scripts/build-release.sh 0.9.0-rc1 && cp dist/payload-0.9.0-rc1.zip .poc-fixtures/release/
//	bash scripts/build-release.sh 0.9.0-rc2 && cp dist/payload-0.9.0-rc2.zip .poc-fixtures/release/
//	PCS_E2E_SETUP=1 go test -run TestRealInstallLifecycle -v ./internal/install

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/ipc"
)

func openPayload(t *testing.T, p string) *zip.Reader {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Skip("payload missing: " + p)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

// brokenPayload copies base but swaps the agent for a program that exits at once.
func brokenPayload(t *testing.T, base *zip.Reader, version string) *zip.Reader {
	dir := t.TempDir()
	src := filepath.Join(dir, "crash.go")
	os.WriteFile(src, []byte("package main\nimport \"os\"\nfunc main() { os.Exit(3) }\n"), 0o644)
	crash := filepath.Join(dir, "crash.exe")
	if out, err := exec.Command("go", "build", "-o", crash, src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	files := Files{Version: version, Files: map[string]string{}}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name string, data []byte) {
		sum := sha256.Sum256(data)
		files.Files[name] = hex.EncodeToString(sum[:])
		w, _ := zw.Create(name)
		w.Write(data)
	}
	for _, f := range base.File {
		if f.Name == FilesName {
			continue
		}
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		rc.Close()
		if f.Name == "pcs-agent.exe" {
			data, _ = os.ReadFile(crash)
		}
		add(f.Name, data)
	}
	fj, _ := json.Marshal(files)
	w, _ := zw.Create(FilesName)
	w.Write(fj)
	zw.Close()
	zr, _ := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	return zr
}

func agentVersion(t *testing.T) string {
	pipe, _ := agentpath.Pipe()
	var st struct {
		Version string `json:"version"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ipc.Call(ctx, pipe, "status", nil, &st); err != nil {
		return "unreachable: " + err.Error()
	}
	return st.Version
}

func TestRealInstallLifecycle(t *testing.T) {
	if os.Getenv("PCS_E2E_SETUP") != "1" {
		t.Skip("set PCS_E2E_SETUP=1 (needs payloads from scripts/build-release.sh)")
	}
	dir, _ := filepath.Abs("../../.poc-fixtures/release")
	a := openPayload(t, filepath.Join(dir, "payload-0.9.0-rc1.zip"))
	b := openPayload(t, filepath.Join(dir, "payload-0.9.0-rc2.zip"))
	root := filepath.Join(t.TempDir(), "Stratus")
	t.Setenv("PCS_HOME", filepath.Join(t.TempDir(), "agent")) // own pipe, locks and data
	l := Layout{Root: root}
	o := Options{Layout: l, System: System{Fake: true}, HealthTimeout: 60 * time.Second,
		Log: func(s string) { t.Log(s) },
		Start: func() error { // what the logon task does: Stratus.exe agent
			cmd := exec.Command(l.Launcher(), "agent")
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200}
			return cmd.Start()
		},
		Health: func(ctx context.Context) error { return AgentHealthy(ctx, 5*time.Second) }}
	defer func() { Uninstall(o) }()

	if _, err := Install(a, o); err != nil {
		t.Fatalf("install rc1: %v", err)
	}
	if v := agentVersion(t); v != "0.9.0-rc1" {
		t.Fatalf("after install: agent %q", v)
	}
	if _, err := Install(b, o); err != nil {
		t.Fatalf("update to rc2: %v", err)
	}
	if v := agentVersion(t); v != "0.9.0-rc2" || l.Previous() != "0.9.0-rc1" {
		t.Fatalf("after update: agent %q previous %q", v, l.Previous())
	}
	res, err := Install(brokenPayload(t, b, "0.9.0-rc3"), o)
	if err == nil || !res.RolledBack {
		t.Fatalf("broken update: %+v %v", res, err)
	}
	if v := agentVersion(t); v != "0.9.0-rc2" || l.Current() != "0.9.0-rc2" {
		t.Fatalf("after broken update: agent %q current %q", v, l.Current())
	}
	if v, err := Rollback(o); err != nil || v != "0.9.0-rc1" {
		t.Fatalf("rollback: %q %v", v, err)
	}
	if v := agentVersion(t); v != "0.9.0-rc1" {
		t.Fatalf("after rollback: agent %q", v)
	}
	if err := Uninstall(o); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if v := agentVersion(t); v[:11] != "unreachable" {
		t.Fatalf("agent still running after uninstall: %q", v)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("program folder left behind: %v", err)
	}
}
