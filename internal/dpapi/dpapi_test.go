package dpapi

import (
	"bytes"
	"testing"
)

func TestProtectUnprotectRoundTrip(t *testing.T) {
	secret := []byte("rclone-config-password-0123456789")
	blob, err := Protect(secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, secret) {
		t.Fatal("protected blob contains the secret")
	}
	got, err := Unprotect(blob)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, secret) {
		t.Fatal("round trip mismatch")
	}
}

func TestUnprotectRejectsTamperedBlob(t *testing.T) {
	blob, _ := Protect([]byte("x"))
	blob[len(blob)-1] ^= 0xff
	if _, err := Unprotect(blob); err == nil {
		t.Fatal("tampered blob accepted")
	}
}

func TestUnprotectRejectsWrongEntropy(t *testing.T) {
	blob, _ := Protect([]byte("x"))
	if _, err := unprotectWithEntropy(blob, []byte("other-purpose")); err == nil {
		t.Fatal("blob opened with a different entropy value")
	}
}
