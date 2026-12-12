package release

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
)

func newSeed(t *testing.T) []byte {
	s := make([]byte, 32)
	rand.Read(s)
	return s
}

func manifest(v string) []byte {
	b, _ := json.Marshal(Manifest{Product: "Stratus", Version: v, Setup: Asset{Name: "Stratus-Setup-" + v + ".exe",
		SHA256: strings.Repeat("a", 64), Size: 10}})
	return b
}

func TestSignedManifestVerifiesOnlyWithTrustedKey(t *testing.T) {
	seed, other := newSeed(t), newSeed(t)
	data := manifest("1.2.0")
	sig, err := Sign(seed, data)
	if err != nil {
		t.Fatal(err)
	}
	m, err := Verify(data, sig, []string{PublicKey(other), PublicKey(seed)})
	if err != nil || m.Version != "1.2.0" {
		t.Fatalf("valid release refused: %v", err)
	}
	if _, err := Verify(data, sig, []string{PublicKey(other)}); err != ErrUntrusted {
		t.Fatalf("unknown key accepted: %v", err)
	}
	tampered := manifest("1.2.1")
	if _, err := Verify(tampered, sig, []string{PublicKey(seed)}); err != ErrUntrusted {
		t.Fatal("tampered manifest accepted")
	}
	if _, err := Verify(data, "not-base64!", []string{PublicKey(seed)}); err != ErrUntrusted {
		t.Fatal("garbage signature accepted")
	}
	bad, _ := json.Marshal(Manifest{Product: "Stratus", Version: "1.0.0"})
	bs, _ := Sign(seed, bad)
	if _, err := Verify(bad, bs, []string{PublicKey(seed)}); err == nil {
		t.Fatal("manifest without a setup hash accepted")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"1.0.1", "1.0.0", true}, {"1.0.0", "1.0.0", false}, {"1.0.0", "1.0.1", false},
		{"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true},
		{"1.0.0", "1.0.0-rc1", true}, {"1.0.0-rc2", "1.0.0-rc1", true}, {"1.0.0-rc1", "1.0.0", false},
		{"v1.2.3", "1.2.2", true},
		{"1.0.0", "0.1.0-dev", true}, {"1.0.0", "dev", true}, {"garbage", "1.0.0", false},
		{"01.0.0", "0.0.1", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
