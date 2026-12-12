// Package release describes a signed Stratus release (ADR-0013): the manifest
// published next to each GitHub Release, its Ed25519 signature, the keys this
// build trusts, and version comparison.
//
// Failure behavior: anything unsigned, signed by an unknown key, malformed or
// not newer than the running version is refused; the caller keeps the current
// version. Verification never needs the network.
package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Asset is one downloadable file of a release.
type Asset struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// Manifest is published as manifest.json and signed as manifest.json.sig.
type Manifest struct {
	Product  string            `json:"product"` // always "Stratus"
	Version  string            `json:"version"` // semver without "v"
	Released string            `json:"released"`
	Setup    Asset             `json:"setup"`              // Stratus-Setup-<version>.exe
	Deps     map[string]string `json:"deps"`               // dependency versions in this build
	NextKey  string            `json:"next_key,omitempty"` // base64 public key trusted from the next release on (rotation)
}

// ErrUntrusted means the signature does not verify with any trusted key.
var ErrUntrusted = errors.New("release: signature not valid for any trusted key")

// Sign returns the base64 signature of data. seed is the 32-byte private seed.
func Sign(seed, data []byte) (string, error) {
	if len(seed) != ed25519.SeedSize {
		return "", fmt.Errorf("release: signing seed must be %d bytes", ed25519.SeedSize)
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(seed), data)), nil
}

// PublicKey returns the base64 public key for seed.
func PublicKey(seed []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey))
}

// Verify checks sig over data against keys (base64 public keys) and parses the manifest.
func Verify(data []byte, sig string, keys []string) (*Manifest, error) {
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sig))
	if err != nil || len(s) != ed25519.SignatureSize {
		return nil, ErrUntrusted
	}
	ok := false
	for _, k := range keys {
		pk, err := base64.StdEncoding.DecodeString(k)
		if err == nil && len(pk) == ed25519.PublicKeySize && ed25519.Verify(pk, data, s) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, ErrUntrusted
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("release: manifest: %w", err)
	}
	if m.Product != "Stratus" || !Valid(m.Version) || len(m.Setup.SHA256) != 64 || m.Setup.Name == "" || m.Setup.Size <= 0 {
		return nil, errors.New("release: manifest incomplete")
	}
	return &m, nil
}

// Valid reports whether v is MAJOR.MINOR.PATCH with an optional -prerelease.
func Valid(v string) bool {
	_, ok := parse(v)
	return ok
}

type semver struct {
	n   [3]int
	pre string
}

func parse(v string) (semver, bool) {
	v = strings.TrimPrefix(v, "v")
	var s semver
	core := v
	if i := strings.IndexByte(v, '-'); i >= 0 {
		core, s.pre = v[:i], v[i+1:]
		if s.pre == "" {
			return s, false
		}
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return s, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || (len(p) > 1 && p[0] == '0') {
			return s, false
		}
		s.n[i] = n
	}
	return s, true
}

// Newer reports whether a is a newer version than b. Unparseable versions
// (such as development builds) are never newer, and anything valid is newer
// than an unparseable b, so a dev build is offered the latest release.
func Newer(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	switch {
	case !okA:
		return false
	case !okB:
		return true
	}
	for i := range x.n {
		if x.n[i] != y.n[i] {
			return x.n[i] > y.n[i]
		}
	}
	// 1.2.3 is newer than 1.2.3-rc1; prereleases compare as text.
	switch {
	case x.pre == y.pre:
		return false
	case x.pre == "":
		return true
	case y.pre == "":
		return false
	}
	return x.pre > y.pre
}
