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
		"docs": "overlaps", "nested": "overlaps", "music": "same files would sync twice", "bad mode": "mode",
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

// ADR-0018: several full mirrors (two-way pairs) may sit side by side; a
// mirror of a folder and of a folder inside it never may, in either order.
func TestValidateSeveralMirrors(t *testing.T) {
	base := t.TempDir()
	mk := func(p string) string { d := filepath.Join(base, p); os.MkdirAll(d, 0o755); return d }
	drew, wife, mom := mk("Drew"), mk("Wife"), mk("Mom")
	siblings := []Pair{
		{Name: "mirror", Local: drew, Remote: "pcs:Family/Drew", Mode: TwoWay}, // the name older versions used
		{Name: "mirror-wife", Local: wife, Remote: "pcs:Family/Wife", Mode: TwoWay},
		{Name: "mirror-mom", Local: mom, Remote: "pcs:Family/Mom", Mode: TwoWay},
	}
	if errs := Validate(siblings, nil); len(errs) != 0 {
		t.Fatalf("sibling mirrors refused: %v", errs)
	}
	child := Pair{Name: "mirror-stuff1", Local: mk("Stuff1"), Remote: "pcs:Family/Drew/stuff1", Mode: TwoWay}
	parent := Pair{Name: "mirror-family", Local: mk("Family"), Remote: "pcs:family", Mode: TwoWay}
	same := Pair{Name: "mirror-wife-2", Local: mk("Wife2"), Remote: "pcs:Family/Wife/", Mode: TwoWay}
	for _, c := range []struct {
		name  string
		pairs []Pair
		bad   []string
	}{
		{"child added after parent", append(append([]Pair{}, siblings...), child), []string{"mirror", "mirror-stuff1"}},
		{"parent added after children", append(append([]Pair{}, siblings...), parent), []string{"mirror", "mirror-wife", "mirror-mom", "mirror-family"}},
		{"parent listed first", append([]Pair{parent}, siblings[0]), []string{"mirror", "mirror-family"}},
		{"same folder twice", append(append([]Pair{}, siblings...), same), []string{"mirror-wife", "mirror-wife-2"}},
	} {
		errs := Validate(c.pairs, nil)
		for _, n := range c.bad {
			if !strings.Contains(errs[n], "same files would sync twice") || !strings.Contains(errs[n], "Syncs page") {
				t.Errorf("%s: %s not refused: %v", c.name, n, errs)
			}
		}
		if len(errs) != len(c.bad) {
			t.Errorf("%s: refused %v, want only %v", c.name, errs, c.bad)
		}
	}
	// A local folder inside another mirror's folder is refused too.
	nested := Pair{Name: "mirror-x", Local: mk(`Drew\inner`), Remote: "pcs:Elsewhere", Mode: TwoWay}
	if errs := Validate(append(append([]Pair{}, siblings...), nested), nil); !strings.Contains(errs["mirror-x"], "local folder overlaps") {
		t.Errorf("nested local folder: %v", errs)
	}
}
