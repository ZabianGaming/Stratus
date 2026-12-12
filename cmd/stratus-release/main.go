// Command stratus-release builds and signs release manifests (ADR-0013).
//
//	stratus-release genkey <seed-file>                 new signing key; prints only the public key
//	stratus-release manifest <version> <setup.exe> <deps.json> <out>
//	stratus-release sign <manifest> <out.sig>          seed from STRATUS_SIGNING_KEY (base64)
//	stratus-release verify <manifest> <sig>            with the keys compiled into this build
//
// The private seed is never printed or logged.
package main

import (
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

	"pcloudsync/internal/release"
)

func main() { os.Exit(run(os.Args[1:])) }

func fail(err error) int {
	fmt.Fprintln(os.Stderr, "stratus-release:", err)
	return 1
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: stratus-release genkey|manifest|sign|verify ...")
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
	default:
		fmt.Fprintln(os.Stderr, "usage: stratus-release genkey|manifest|sign|verify ...")
		return 2
	}
	return 0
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
