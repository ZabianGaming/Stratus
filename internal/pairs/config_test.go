package pairs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidatePairs(t *testing.T) {
	base := t.TempDir()
	mk := func(p string) string { d := filepath.Join(base, p); os.MkdirAll(d, 0o755); return d }
	docs, music, nested := mk("Docs"), mk("Music"), mk(`Docs\Inner`)
	cfapiRoot := mk("Cloud")
	pairs := []Pair{
		{Name: "docs", Local: docs, Remote: "pcs:Documents", Mode: TwoWay},
		{Name: "nested", Local: nested, Remote: "pcs:Other", Mode: TwoWay},
		{Name: "music", Local: music, Remote: "pcs:Documents/Music", Mode: Upload},
		{Name: "bad mode", Local: mk("X"), Remote: "pcs:X", Mode: "sideways"},
		{Name: "mirror-unconfirmed", Local: mk("M"), Remote: "pcs:M", Mode: Mirror},
		{Name: "mirror-ok", Local: mk("N"), Remote: "pcs:N", Mode: Mirror, ConfirmMirror: true},
		{Name: "relative", Local: "rel", Remote: "pcs:R", Mode: TwoWay},
		{Name: "in-cfapi", Local: filepath.Join(cfapiRoot, "sub"), Remote: "pcs:Q", Mode: TwoWay},
		{Name: "under-root-scope", Local: mk("S"), Remote: "pcs:Family/Photos", Mode: TwoWay},
		{Name: "excluded-scope", Local: mk("T"), Remote: "pcs:Family/Scans", Mode: TwoWay},
		{Name: "dup", Local: mk("U"), Remote: "pcs:U", Mode: TwoWay},
		{Name: "DUP", Local: mk("V"), Remote: "pcs:V", Mode: TwoWay},
	}
	roots := []RootScope{{Local: cfapiRoot, Remote: "pcs:Family", Excluded: []string{"Scans"}}}
	errs := Validate(pairs, roots)
	want := map[string]string{
		"docs": "overlaps", "nested": "overlaps", "music": "remote", "bad mode": "mode",
		"mirror-unconfirmed": "confirm", "relative": "absolute", "in-cfapi": "sync root",
		"under-root-scope": "owned by", "DUP": "same name",
	}
	for name, frag := range want {
		if !strings.Contains(errs[name], frag) {
			t.Errorf("pair %q: error %q, want %q", name, errs[name], frag)
		}
	}
	for _, ok := range []string{"mirror-ok", "excluded-scope"} {
		if errs[ok] != "" {
			t.Errorf("pair %q refused: %s", ok, errs[ok])
		}
	}
}

func TestCanonicalResolvesSubstAlias(t *testing.T) {
	dir := t.TempDir()
	c1, err := Canonical(dir)
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := Canonical(strings.ToUpper(dir) + `\.`)
	if !strings.EqualFold(c1, c2) {
		t.Fatalf("canonical forms differ: %q vs %q", c1, c2)
	}
}

func TestRemoteContains(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"pcs:", "pcs:Docs", true},
		{"pcs:Docs", "pcs:Docs/Sub", true},
		{"pcs:Docs", "pcs:Docs2", false},
		{"pcs:docs", "pcs:Docs/x", true}, // pCloud names are case-insensitive
		{"pcs:Docs", "other:Docs", false},
	}
	for _, c := range cases {
		if got := remoteContains(c.a, c.b); got != c.want {
			t.Errorf("remoteContains(%q,%q)=%v", c.a, c.b, got)
		}
	}
}
