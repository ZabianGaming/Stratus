package mount

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/drive"
	"pcloudsync/internal/rcloneconf"
)

func TestCommandIsCloudOnlyVFSMount(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "cloud", Remote: "pcs:", Letter: "K"}, Bin: "rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `C:\x\vfs\cloud`, LogDir: `C:\x\logs`, PasswordCommand: []string{"pcs-agent.exe", "credhelper"}}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	for _, want := range []string{"mount pcs: K:", "--vfs-cache-mode full", `--cache-dir C:\x\vfs\cloud`,
		"--vfs-cache-max-size", "--rc-addr 127.0.0.1:", "--exclude *.partial"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	if _, p := w.proc.Creds(); strings.Contains(line, p) {
		t.Fatal("rc password on the command line")
	}
}

func TestMountArgsCacheSizeAgeAndDir(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "pcloud", Remote: "pcs:", Letter: "P", CacheMaxSize: "2048M"}, Bin: "rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `E:\Stratus cache\pcloud`, LogDir: `C:\x\logs`}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	for _, want := range []string{"--vfs-cache-max-size 2048M", "--vfs-cache-max-age 87600h", `--cache-dir E:\Stratus cache\pcloud`} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
}

// The drive's speed flags (ADR-0023): a fixed volume serial so Windows keeps
// what it learned about the drive across restarts, a small read-ahead for
// previews, the size checked every 15 s, and a free-space floor.
func TestMountArgsSpeedFlags(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "pcloud", Remote: "pcs:", Letter: "P", CacheMaxSize: "5120M"}, Bin: "rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `C:\x\vfs\pcloud`, LogDir: `C:\x\logs`,
		VolumeSerial: 0x1a2b3c4d, MinFreeSpace: "20G"}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	for _, want := range []string{"-o VolumeSerialNumber=1a2b3c4d", "--buffer-size 1M",
		"--vfs-cache-poll-interval 15s", "--vfs-cache-min-free-space 20G"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	w.VolumeSerial, w.MinFreeSpace = 0, ""
	line = strings.Join(w.Command(context.Background()).Args, " ")
	if strings.Contains(line, "VolumeSerialNumber") || strings.Contains(line, "min-free-space") {
		t.Fatalf("unset serial or floor must not be passed: %s", line)
	}
}

// Cached files are checked by size and modified time, not an MD5 pCloud must
// be asked for per file; the fork's mount prefetches the start and end of
// photos and videos (fork P-13, ADR-0023). The official rclone does not know
// --prefetch-media, so it is passed only when set.
func TestMountArgsFastFingerprintAndPrefetch(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "pcloud", Remote: "pcs:", Letter: "P"}, Bin: "pcs-rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `C:\x\vfs\pcloud`, LogDir: `C:\x\logs`, Prefetch: 300}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	for _, want := range []string{"--vfs-fast-fingerprint", "--prefetch-media 300"} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	w.Prefetch = 0
	if line := strings.Join(w.Command(context.Background()).Args, " "); strings.Contains(line, "prefetch") {
		t.Fatalf("prefetch passed while off: %s", line)
	}
}

// The saved index (fork P-14, ADR-0023): the drive mounts the pcsindex wrapper
// over its remote and keeps listings without a time limit, since the index's
// feed reports every change.
func TestMountArgsIndex(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "pcloud", Remote: "pcs:", Letter: "P"}, Bin: "pcs-rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `C:\x\vfs\pcloud`, LogDir: `C:\x\logs`, IndexPath: `C:\x\index\pcloud.db`}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	if !strings.Contains(line, `mount :pcsindex,remote='pcs:',index_path='C:\x\index\pcloud.db': P:`) || !strings.Contains(line, "--dir-cache-time 8760h") {
		t.Fatalf("index not mounted: %s", line)
	}
	w.IndexPath = ""
	if line := strings.Join(w.Command(context.Background()).Args, " "); !strings.Contains(line, "mount pcs: P:") || !strings.Contains(line, "--dir-cache-time 5m") {
		t.Fatalf("without an index: %s", line)
	}
}

// The header store (fork P-15) is passed only when both its folder and size are set.
func TestMountArgsHeaderStore(t *testing.T) {
	w := &Worker{Mount: Mount{Name: "pcloud", Remote: "pcs:", Letter: "P"}, Bin: "pcs-rclone.exe",
		Config: `C:\x\rclone.conf`, CacheDir: `C:\x\vfs\pcloud`, LogDir: `C:\x\logs`,
		HeaderCacheDir: `C:\x\vfs\pcloud-headers`, HeaderCacheMax: "4096M"}
	line := strings.Join(w.Command(context.Background()).Args, " ")
	if !strings.Contains(line, `--header-cache-dir C:\x\vfs\pcloud-headers --header-cache-max-size 4096M`) {
		t.Fatalf("header store not passed: %s", line)
	}
	if strings.Contains(line, "--header-fill") {
		t.Fatalf("fill without being asked: %s", line)
	}
	// The background fill (P-16) needs the saved index: it fills from its list.
	w.HeaderFill = true
	if line := strings.Join(w.Command(context.Background()).Args, " "); strings.Contains(line, "--header-fill") {
		t.Fatalf("fill without the index: %s", line)
	}
	w.IndexPath = `C:\x\index\pcloud.db`
	if line := strings.Join(w.Command(context.Background()).Args, " "); !strings.Contains(line, "--header-fill") {
		t.Fatalf("fill not passed: %s", line)
	}
	w.HeaderCacheMax = ""
	if line := strings.Join(w.Command(context.Background()).Args, " "); strings.Contains(line, "header-cache") {
		t.Fatalf("header store passed while off: %s", line)
	}
}

func TestIndexRemoteQuotes(t *testing.T) {
	got := IndexRemote("pcs:", `C:\Users\O'Neil\Stratus home\index\pcloud.db`)
	want := `:pcsindex,remote='pcs:',index_path='C:\Users\O''Neil\Stratus home\index\pcloud.db':`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
}

func TestValidateRejectsUnsafeLetters(t *testing.T) {
	for _, l := range []string{"", "C", "c", "A", "1", "PP"} {
		if err := (Mount{Name: "m", Remote: "pcs:", Letter: l}).Validate(); err == nil {
			t.Errorf("letter %q accepted", l)
		}
	}
}

func TestValidateAllowsP(t *testing.T) {
	// The agent decides about P at start (ADR-0019): only with no pCloud app or
	// other pCloud drive present.
	if err := (Mount{Name: "pcloud", Remote: "pcs:", Letter: "p"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func freeLetter() string {
	for c := 'Y'; c >= 'H'; c-- {
		if _, err := os.Stat(string(c) + `:\`); err != nil {
			if _, err := drive.Target(string(c)); err == drive.ErrNotMapped {
				return string(c)
			}
		}
	}
	return ""
}

// TestMountServesAndWritesThrough mounts a local-folder remote with the
// official rclone + WinFsp, reads and writes through the drive letter, and
// checks the letter disappears when the process dies.
func TestMountServesAndWritesThrough(t *testing.T) {
	testMountServesAndWritesThrough(t, "../../.poc-fixtures/bin/rclone.exe", false)
}

// The same with the fork's mount (fork P-12, ADR-0023): a local remote has no
// pCloud IDs, so every item takes the fallback file ID and must still work.
func TestForkMountServesAndWritesThrough(t *testing.T) {
	testMountServesAndWritesThrough(t, "../../.tools/out/pcs-rclone.exe", true)
}

// fileIndex is the file ID Windows reports for path.
func fileIndex(t *testing.T, path string) uint64 {
	t.Helper()
	h, err := windows.CreateFile(windows.StringToUTF16Ptr(path), 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		t.Fatal(err)
	}
	return uint64(fi.FileIndexHigh)<<32 | uint64(fi.FileIndexLow)
}

func testMountServesAndWritesThrough(t *testing.T, rel string, fork bool) {
	bin, _ := filepath.Abs(rel)
	if _, err := os.Stat(bin); err != nil {
		t.Skip(rel + " not available")
	}
	if _, err := os.Stat(`C:\Program Files (x86)\WinFsp\bin\winfsp-x64.dll`); err != nil {
		t.Skip("WinFsp not installed")
	}
	letter := freeLetter()
	if letter == "" {
		t.Skip("no free letter")
	}
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote")
	os.MkdirAll(remote, 0o755)
	os.WriteFile(filepath.Join(remote, "hello.txt"), []byte("from cloud"), 0o600)
	enc, _ := rcloneconf.Encrypt([]byte("[fx]\ntype = alias\nremote = "+remote+"\n"), "Mount-Pass")
	conf := filepath.Join(dir, "rclone.conf")
	os.WriteFile(conf, enc, 0o600)
	helper := filepath.Join(dir, "pw.cmd")
	os.WriteFile(helper, []byte("@echo off\r\necho Mount-Pass\r\n"), 0o600)
	w := &Worker{Mount: Mount{Name: "fx", Remote: "fx:", Letter: letter, CacheMaxSize: "1G"}, Bin: bin, Config: conf,
		CacheDir: filepath.Join(dir, "vfs"), LogDir: dir, PasswordCommand: []string{helper},
		VolumeSerial: 0x5a17c0de, MinFreeSpace: "1M"}
	if fork { // only the fork knows --prefetch-media (P-13); a jpg makes it run
		w.Prefetch = 10
		// The pcsindex connection string (P-14) must parse in a real process; over
		// a non-pCloud remote it serves the remote itself.
		w.IndexPath = filepath.Join(dir, "index dir", "fx.db")
		w.HeaderCacheDir, w.HeaderCacheMax = filepath.Join(dir, "header store"), "10M" // P-15 flags parse
		os.WriteFile(filepath.Join(remote, "photo.jpg"), []byte("jpeg bytes"), 0o600)
	}
	// In pCloud this file is named "odd: who?, me.txt"; rclone stores the characters
	// Windows does not allow as full-width ones on a local disk.
	os.WriteFile(filepath.Join(remote, "odd\uff1a who\uff1f, me.txt"), []byte("odd"), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	cmd := w.Command(ctx)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); cmd.Wait() }()

	root := letter + `:\`
	deadline := time.Now().Add(30 * time.Second)
	for {
		if b, err := os.ReadFile(root + "hello.txt"); err == nil && string(b) == "from cloud" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mount did not serve hello.txt")
		}
		time.Sleep(300 * time.Millisecond)
	}
	if err := w.Health(context.Background()); err != nil {
		t.Fatalf("health: %v", err)
	}
	// Search results open at the name the drive shows (ADR-0025).
	if b, err := os.ReadFile(DrivePath(letter, "odd: who?, me.txt")); err != nil || string(b) != "odd" {
		names, _ := os.ReadDir(root)
		t.Fatalf("file with characters Windows does not allow: %q %v (drive shows %+q)", b, err, names)
	}
	res, err := w.Search(context.Background(), SearchQuery{Text: "hello"})
	if fork && (err != nil || res.State != "none") || !fork && err != ErrNoSearch {
		t.Fatalf("search without an index: %+v %v", res, err)
	}
	sz, err := w.Sizes(context.Background(), "")
	if fork && (err != nil || sz.State != "none") || !fork && err != ErrNoSearch {
		t.Fatalf("sizes without an index: %+v %v", sz, err)
	}
	du, err := w.Duplicates(context.Background(), DupQuery{Scan: "start"})
	if fork && (err != nil || du.State != "none") || !fork && err != ErrNoSearch {
		t.Fatalf("duplicates without an index: %+v %v", du, err)
	}
	// The fork reports file IDs from pCloud IDs; a local remote has none, so
	// it uses the fallback range (bit 63), which the official build never does.
	if idx := fileIndex(t, root+"hello.txt"); (idx>>63 == 1) != fork {
		t.Fatalf("file ID %#x: fork=%v", idx, fork)
	}
	// WinFsp takes the fixed serial (ADR-0023), so Windows sees the same disk
	// after every mount.
	var serial uint32
	if err := windows.GetVolumeInformation(windows.StringToUTF16Ptr(root), nil, 0, &serial, nil, nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	if serial != 0x5a17c0de {
		t.Fatalf("volume serial %08x, want 5a17c0de", serial)
	}
	if err := os.WriteFile(root+"new.txt", []byte("written via mount"), 0o600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(remote, "new.txt")); string(b) == "written via mount" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("write did not reach the remote")
		}
		time.Sleep(300 * time.Millisecond)
	}
	cmd.Process.Kill()
	cmd.Wait()
	deadline = time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(root); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("drive letter survived the mount process")
		}
		time.Sleep(200 * time.Millisecond)
	}
}
