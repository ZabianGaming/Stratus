package main

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// lockPage adds a Content-Security-Policy to the dashboard: only the page's own
// script (marked with a per-window random nonce) may run, nothing may be loaded
// from the network, and forms and <base> are disabled. File names and errors
// shown on the page come from pCloud and other PCs; they are escaped, and this
// is the second line of defence, since an injected script could call the
// agent bindings. Inline event-handler attributes are blocked by the policy,
// so the page must attach handlers from its script.
func lockPage(html string) string {
	b := make([]byte, 16)
	rand.Read(b)
	nonce := hex.EncodeToString(b)
	csp := `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-` + nonce +
		`'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'">`
	html = strings.Replace(html, `<meta charset="utf-8">`, `<meta charset="utf-8">`+"\n"+csp, 1)
	return strings.Replace(html, "<script>", `<script nonce="`+nonce+`">`, 1)
}
