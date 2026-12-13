// Command stratus-release builds and signs release manifests (ADR-0013).
//
//	stratus-release genkey <seed-file>                 new signing key; prints only the public key
//	stratus-release pubkey <seed-file>                 public key of a saved seed (check a backup copy)
//	stratus-release manifest <version> <setup.exe> <deps.json> <out>
//	stratus-release sign <manifest> <out.sig>          seed from STRATUS_SIGNING_KEY (base64)
//	stratus-release verify <manifest> <sig>            with the keys compiled into this build
//	stratus-release payload <version> <dir> <deps.json> <out.zip>
//	                                                   files.json + zip of every file in dir
//
// The private seed is never printed or logged.
package main

import (
	"archive/zip"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pcloudsync/internal/install"
	"pcloudsync/internal/release"
)

func main() { os.Exit(run(os.Args[1:])) }

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "stratus-release:", err)
	return 1
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: stratus-release genkey|pubkey|manifest|sign|verify ...")
		return 2
	}
	switch {
	case args[0] == "genkey" && len(args) == 2:
		seed := make([]byte, 32)
		if _, err := rand.Read(seed); err != nil {
			return fail(err)
		}
		f, err := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fail(err)
		}
		f.WriteString(base64.StdEncoding.EncodeToString(seed))
		if err := f.Close(); err != nil {
			return fail(err)
		}
		fmt.Println(release.PublicKey(seed))
	case args[0] == "pubkey" && len(args) == 2:
		b, err := os.ReadFile(args[1])
		if err != nil {
			return fail(err)
		}
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(seed) != 32 {
			return fail(fmt.Errorf("%s is not a signing seed", args[1]))
		}
		pk := release.PublicKey(seed)
		trusted := "NOT trusted by this build"
		for _, k := range release.TrustedKeys {
			if k == pk {
				trusted = "trusted by this build"
			}
		}
		fmt.Println(pk, "("+trusted+")")
	case args[0] == "manifest" && len(args) == 5:
		sum, size, err := hashFile(args[2])
		if err != nil {
			return fail(err)
		}
		deps := map[string]string{}
		if b, err := os.ReadFile(args[3]); err != nil {
			return fail(err)
		} else if err := json.Unmarshal(b, &deps); err != nil {
			return fail(err)
		}
		v := strings.TrimPrefix(args[1], "v")
		if !release.Valid(v) {
			return fail(fmt.Errorf("invalid version %q", args[1]))
		}
		m := release.Manifest{Product: "Stratus", Version: v, Released: time.Now().UTC().Format(time.RFC3339),
			Setup: release.Asset{Name: filepath.Base(args[2]), SHA256: sum, Size: size}, Deps: deps}
		b, _ := json.MarshalIndent(m, "", "  ")
		if err := os.WriteFile(args[4], b, 0o644); err != nil {
			return fail(err)
		}
	case args[0] == "sign" && len(args) == 3:
		seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("STRATUS_SIGNING_KEY")))
		if err != nil || len(seed) != 32 {
			return fail(fmt.Errorf("STRATUS_SIGNING_KEY missing or not a base64 32-byte seed"))
		}
		data, err := os.ReadFile(args[1])
		if err != nil {
			return fail(err)
		}
		sig, err := release.Sign(seed, data)
		if err != nil {
			return fail(err)
		}
		if _, err := release.Verify(data, sig, release.TrustedKeys); err != nil {
			return fail(fmt.Errorf("the signing key is not one this build trusts: %w", err))
		}
		if err := os.WriteFile(args[2], []byte(sig), 0o644); err != nil {
			return fail(err)
		}
	case args[0] == "verify" && len(args) == 3:
		data, err := os.ReadFile(args[1])
		if err != nil {
			return fail(err)
		}
		sig, err := os.ReadFile(args[2])
		if err != nil {
			return fail(err)
		}
		m, err := release.Verify(data, string(sig), release.TrustedKeys)
		if err != nil {
			return fail(err)
		}
		fmt.Printf("verified Stratus %s (%s)\n", m.Version, m.Setup.Name)
	case args[0] == "payload" && len(args) == 5:
		if err := buildPayload(strings.TrimPrefix(args[1], "v"), args[2], args[3], args[4]); err != nil {
			return fail(err)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: stratus-release genkey|pubkey|manifest|sign|verify|payload ...")
		return 2
	}
	return 0
}

// buildPayload writes files.json (version, per-file SHA-256, dependency
// versions) into dir and zips every regular file of dir into out.
func buildPayload(version, dir, depsFile, out string) error {
	if !release.Valid(version) {
		return fmt.Errorf("invalid version %q", version)
	}
	deps := map[string]string{}
	if b, err := os.ReadFile(depsFile); err != nil {
		return err
	} else if err := json.Unmarshal(b, &deps); err != nil {
		return err
	}
	files := install.Files{Version: version, Files: map[string]string{}, Deps: deps}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() || e.Name() == install.FilesName {
			continue
		}
		sum, _, err := hashFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		files.Files[e.Name()] = sum
	}
	for _, need := range []string{install.LauncherName, "pcs-agent.exe", "pcs-tray.exe", "pcs-rclone.exe", "rclone.exe"} {
		if _, ok := files.Files[need]; !ok {
			return fmt.Errorf("payload is missing %s", need)
		}
	}
	fj, _ := json.MarshalIndent(files, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, install.FilesName), fj, 0o644); err != nil {
		return err
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for name := range files.Files {
		if err := addFile(zw, filepath.Join(dir, name), name); err != nil {
			f.Close()
			return err
		}
	}
	if err := addFile(zw, filepath.Join(dir, install.FilesName), install.FilesName); err != nil {
		f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func addFile(zw *zip.Writer, path, name string) error {
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer src.Close()
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
	if err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return err
}

func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
