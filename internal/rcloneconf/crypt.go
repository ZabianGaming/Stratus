// Package rcloneconf reads and writes rclone configuration files, including
// rclone's "RCLONE_ENCRYPT_V0" encrypted format (see rclone fs/config/crypt.go,
// v1.76.1): key = SHA256("[" + password + "][rclone-config]"), payload =
// base64(nonce[24] || secretbox(plaintext)). The agent owns every write to the
// config, so it implements the format directly instead of driving rclone's
// interactive "config encryption" commands.
package rcloneconf

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"

	"golang.org/x/crypto/nacl/secretbox"
)

const header = "RCLONE_ENCRYPT_V0:"

// ErrBadPassword means the ciphertext could not be opened with the password.
var ErrBadPassword = errors.New("rclone config: wrong password or corrupt data")

func key(password string) (*[32]byte, error) {
	// rclone applies NFKC normalisation and rejects surrounding spaces. Limiting
	// passwords to printable ASCII makes NFKC the identity, so keys match rclone's.
	if password == "" || strings.TrimSpace(password) != password {
		return nil, errors.New("rclone config: empty password or surrounding spaces")
	}
	for _, r := range password {
		if r < 0x20 || r > 0x7e {
			return nil, errors.New("rclone config: password must be printable ASCII")
		}
	}
	sum := sha256.Sum256([]byte("[" + password + "][rclone-config]"))
	return &sum, nil
}

// IsEncrypted reports whether the first meaningful line is the V0 header.
func IsEncrypted(data []byte) bool {
	s := bufio.NewScanner(bytes.NewReader(data))
	for s.Scan() {
		l := strings.TrimSpace(s.Text())
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";") {
			continue
		}
		return l == header
	}
	return false
}

// Encrypt produces an rclone-compatible encrypted config.
func Encrypt(plain []byte, password string) ([]byte, error) {
	k, err := key(password)
	if err != nil {
		return nil, err
	}
	var nonce [24]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	box := secretbox.Seal(nonce[:], plain, &nonce, k)
	var b bytes.Buffer
	b.WriteString("# Encrypted rclone configuration File\n\n" + header + "\n")
	b.WriteString(base64.StdEncoding.EncodeToString(box))
	b.WriteString("\n")
	return b.Bytes(), nil
}

// Decrypt opens an encrypted config. Plaintext input is rejected: the agent
// never accepts an unencrypted config at its own path.
func Decrypt(data []byte, password string) ([]byte, error) {
	k, err := key(password)
	if err != nil {
		return nil, err
	}
	if !IsEncrypted(data) {
		return nil, errors.New("rclone config: not encrypted")
	}
	i := bytes.Index(data, []byte(header))
	payload := strings.Join(strings.Fields(string(data[i+len(header):])), "")
	box, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, fmt.Errorf("rclone config: bad base64: %w", err)
	}
	if len(box) < 24+secretbox.Overhead {
		return nil, errors.New("rclone config: data too short")
	}
	var nonce [24]byte
	copy(nonce[:], box[:24])
	out, ok := secretbox.Open(nil, box[24:], &nonce, k)
	if !ok {
		return nil, ErrBadPassword
	}
	return out, nil
}

// Sections maps section name to key/value pairs.
type Sections map[string]map[string]string

// Parse reads the INI subset rclone writes. It is strict: a key outside a
// section is an error rather than something silently dropped.
func Parse(plain []byte) (Sections, error) {
	out := Sections{}
	var cur map[string]string
	s := bufio.NewScanner(bytes.NewReader(plain))
	s.Buffer(make([]byte, 64*1024), 1<<20)
	for n := 1; s.Scan(); n++ {
		l := strings.TrimSpace(s.Text())
		switch {
		case l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";"):
		case strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]"):
			cur = map[string]string{}
			out[l[1:len(l)-1]] = cur
		default:
			k, v, ok := strings.Cut(l, "=")
			if !ok || cur == nil {
				return nil, fmt.Errorf("rclone config: line %d: unexpected content", n)
			}
			cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out, s.Err()
}

// Format renders sections deterministically (sorted names and keys).
func Format(secs Sections) []byte {
	names := make([]string, 0, len(secs))
	for n := range secs {
		names = append(names, n)
	}
	sort.Strings(names)
	var b bytes.Buffer
	for i, n := range names {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[%s]\n", n)
		keys := make([]string, 0, len(secs[n]))
		for k := range secs[n] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s = %s\n", k, secs[n][k])
		}
	}
	return b.Bytes()
}
