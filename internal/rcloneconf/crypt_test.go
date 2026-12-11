package rcloneconf

import (
	"bytes"
	"strings"
	"testing"
)

const samplePlain = "[pcs]\ntype = pcloud\nhostname = api.pcloud.com\ntoken = {\"access_token\":\"SECRET-TOKEN\"}\n"

func TestEncryptDecryptRoundTrip(t *testing.T) {
	enc, err := Encrypt([]byte(samplePlain), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc, []byte("SECRET-TOKEN")) {
		t.Fatal("ciphertext contains the plaintext token")
	}
	if !IsEncrypted(enc) {
		t.Fatal("IsEncrypted = false for encrypted output")
	}
	got, err := Decrypt(enc, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != samplePlain {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

func TestDecryptWrongPasswordFails(t *testing.T) {
	enc, _ := Encrypt([]byte(samplePlain), "one")
	if _, err := Decrypt(enc, "two"); err == nil {
		t.Fatal("decrypt with the wrong password succeeded")
	}
}

func TestEncryptUsesFreshNonce(t *testing.T) {
	a, _ := Encrypt([]byte(samplePlain), "p")
	b, _ := Encrypt([]byte(samplePlain), "p")
	if bytes.Equal(a, b) {
		t.Fatal("two encryptions are identical: nonce reused")
	}
}

func TestDecryptRejectsTruncatedData(t *testing.T) {
	if _, err := Decrypt([]byte("RCLONE_ENCRYPT_V0:\nAAAA\n"), "p"); err == nil {
		t.Fatal("truncated ciphertext accepted")
	}
}

func TestPlaintextIsNotEncrypted(t *testing.T) {
	if IsEncrypted([]byte(samplePlain)) {
		t.Fatal("plaintext reported as encrypted")
	}
	if !strings.Contains(string(mustEncrypt(t)), "RCLONE_ENCRYPT_V0:") {
		t.Fatal("missing rclone V0 header")
	}
}

func mustEncrypt(t *testing.T) []byte {
	t.Helper()
	b, err := Encrypt([]byte(samplePlain), "p")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseSections(t *testing.T) {
	s, err := Parse([]byte("; c\n[a]\ntype = pcloud\nroot_folder_id = 42\n\n[b]\ntype=local\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s["a"]["type"] != "pcloud" || s["a"]["root_folder_id"] != "42" || s["b"]["type"] != "local" {
		t.Fatalf("bad parse: %#v", s)
	}
}

func TestParseRejectsKeyOutsideSection(t *testing.T) {
	if _, err := Parse([]byte("type = pcloud\n")); err == nil {
		t.Fatal("key outside a section accepted")
	}
}
