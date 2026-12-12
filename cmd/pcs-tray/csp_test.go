package main

import (
	"regexp"
	"strings"
	"testing"
)

func TestDashboardIsLockedByCSP(t *testing.T) {
	out := lockPage(indexHTML)
	m := regexp.MustCompile(`script-src 'nonce-([0-9a-f]{32})'`).FindStringSubmatch(out)
	if m == nil || !strings.Contains(out, "default-src 'none'") {
		t.Fatal("CSP meta missing")
	}
	if strings.Index(out, "Content-Security-Policy") > strings.Index(out, "<style>") {
		t.Fatal("CSP must come before any content")
	}
	if n := strings.Count(out, "<script"); n != 1 || !strings.Contains(out, `<script nonce="`+m[1]+`">`) {
		t.Fatalf("want exactly one nonce-marked script, got %d", n)
	}
	if lockPage(indexHTML) == out {
		t.Fatal("nonce must differ per window")
	}
	// The policy blocks inline handler attributes, so the page must not use them.
	if h := regexp.MustCompile(`(?i)<[^>]+\son[a-z]+\s*=`).FindString(indexHTML); h != "" {
		t.Fatalf("inline event handler would be blocked by CSP: %s", h)
	}
}
