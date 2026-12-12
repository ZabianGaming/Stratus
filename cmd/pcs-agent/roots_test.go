package main

import (
	"path/filepath"
	"strings"
	"testing"

	"pcloudsync/internal/ondemand"
)

func TestValidateRootsRejectsUnsafeLayouts(t *testing.T) {
	base := t.TempDir()
	roots := []ondemand.Root{
		{Name: "a", Remote: "pcs:A", Local: filepath.Join(base, "A")},
		{Name: "nested", Remote: "pcs:B", Local: filepath.Join(base, "A", "inner")},
		{Name: "drive", Remote: "pcs:C", Local: `C:\`},
		{Name: "pee", Remote: "pcs:D", Local: filepath.Join(base, "D"), Letter: "P"},
		{Name: "l1", Remote: "pcs:E", Local: filepath.Join(base, "E"), Letter: "L"},
		{Name: "l2", Remote: "pcs:F", Local: filepath.Join(base, "F"), Letter: "l"},
		{Name: "", Remote: "pcs:G", Local: filepath.Join(base, "G")},
		{Name: "noremote", Local: filepath.Join(base, "H")},
		{Name: "ok", Remote: "pcs:I", Local: filepath.Join(base, "I"), Letter: "M"},
	}
	errs := validateRoots(roots)
	want := map[string]string{"a": "overlaps", "nested": "overlaps", "drive": "drive root", "pee": "reserved",
		"l2": "already used", "": "invalid", "noremote": "no remote"}
	for name, frag := range want {
		if !strings.Contains(errs[name], frag) {
			t.Errorf("root %q: error %q, want it to mention %q", name, errs[name], frag)
		}
	}
	if errs["ok"] != "" || errs["l1"] != "" {
		t.Errorf("valid roots refused: ok=%q l1=%q", errs["ok"], errs["l1"])
	}
}

func TestPairsRefuseWithoutConfiguredLease(t *testing.T) {
	if _, err := buildLeaser(settings{Remote: "pcs"}); err == nil {
		t.Fatal("lease built without lease_root_id")
	}
}
