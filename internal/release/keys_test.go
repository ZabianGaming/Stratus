package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

// Installed copies can only ever accept keys listed here, so a release must
// always carry a primary and an independent backup key.
func TestTrustedKeysIncludeABackup(t *testing.T) {
	if len(TrustedKeys) < 2 {
		t.Fatalf("%d trusted key(s): a backup key is required", len(TrustedKeys))
	}
	seen := map[string]bool{}
	for _, k := range TrustedKeys {
		b, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(b) != ed25519.PublicKeySize {
			t.Fatalf("invalid trusted key %q", k)
		}
		if seen[k] {
			t.Fatalf("duplicate trusted key %q", k)
		}
		seen[k] = true
	}
}

func TestVerifyAcceptsAnyTrustedKey(t *testing.T) {
	primary, backup := make([]byte, 32), make([]byte, 32)
	backup[0] = 1
	keys := []string{PublicKey(primary), PublicKey(backup)}
	m := []byte(`{"product":"Stratus","version":"1.0.0","setup":{"name":"s.exe","sha256":"` +
		"0000000000000000000000000000000000000000000000000000000000000000" + `","size":1}}`)
	for _, seed := range [][]byte{primary, backup} {
		sig, _ := Sign(seed, m)
		if _, err := Verify(m, sig, keys); err != nil {
			t.Fatalf("signature by a trusted key refused: %v", err)
		}
	}
}
