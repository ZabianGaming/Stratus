package main

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestPageCallsOnlyDefinedFunctions catches a page function that is called but
// no longer defined: in a click handler that throws silently, so the button
// just does nothing (the cache Save button did, after a UI rewrite).
func TestPageCallsOnlyDefinedFunctions(t *testing.T) {
	i := strings.Index(indexHTML, "<script>")
	j := strings.LastIndex(indexHTML, "</script>")
	if i < 0 || j < i {
		t.Fatal("page script not found")
	}
	js := codeOnly(indexHTML[i+len("<script>") : j])

	defined := map[string]bool{}
	for _, re := range []string{
		`\bfunction\s*\*?\s*([A-Za-z_$][\w$]*)`,                     // function f(
		`\b(?:const|let|var)\s+([A-Za-z_$][\w$]*)`,                  // const f =
		`([A-Za-z_$][\w$]*)\s*=>`,                                   // x => (a parameter)
		`\(([^()]*)\)\s*=>`,                                         // (a, b) =>
		`\bfunction\s*[\w$]*\s*\(([^()]*)\)`,                        // function f(a, b)
		`\b(?:const|let|var)\s*[\[{]([^\]}=]*)[\]}]\s*=`,            // const [a, b] =
		`\bcatch\s*\(\s*([A-Za-z_$][\w$]*)`,                         // catch (e)
		`\bfor\s*\(\s*(?:const|let|var)\s*[\[{]([^\]}]*)`,           // for (const [k, v] of
		`(?m)^\s*(?:async\s+)?([A-Za-z_$][\w$]*)\s*\([^()]*\)\s*\{`, // method() { in an object
		`[{,]\s*(?:async\s+)?([A-Za-z_$][\w$]*)\s*\([^()]*\)\s*\{`,  // { get(k) {, set(k, v) {
		`[,;]\s*([A-Za-z_$][\w$]*)\s*=[^=]`,                         // const a = 1, f = x => …
	} {
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(js, -1) {
			for _, n := range regexp.MustCompile(`[A-Za-z_$][\w$]*`).FindAllString(m[1], -1) {
				defined[n] = true
			}
		}
	}
	// Language words and browser globals the page calls.
	for _, n := range strings.Fields(`if for while switch catch function return typeof await async new
		parseInt parseFloat isNaN isFinite setTimeout clearTimeout setInterval clearInterval matchMedia
		requestAnimationFrame encodeURIComponent decodeURIComponent fetch alert confirm structuredClone queueMicrotask`) {
		defined[n] = true
	}

	missing := map[string]bool{}
	// A lower-case name called directly, not as a method (no "." before it).
	for _, m := range regexp.MustCompile(`(?:^|[^.\w$])([a-z_$][\w$]*)\s*\(`).FindAllStringSubmatch(js, -1) {
		if !defined[m[1]] {
			missing[m[1]] = true
		}
	}
	if len(missing) > 0 {
		var names []string
		for n := range missing {
			names = append(names, n)
		}
		sort.Strings(names)
		t.Fatalf("the page calls functions it does not define: %v", names)
	}
}

// codeOnly blanks string and comment text in a script, keeping the code
// inside template literals' ${...}.
func codeOnly(js string) string {
	var b strings.Builder
	var tmpl []int // brace depth at each open template's ${
	depth := 0
	for i := 0; i < len(js); i++ {
		c := js[i]
		switch {
		case c == '/' && i+1 < len(js) && js[i+1] == '/':
			for i < len(js) && js[i] != '\n' {
				i++
			}
			b.WriteByte('\n')
		case c == '/' && i+1 < len(js) && js[i+1] == '*':
			k := strings.Index(js[i+2:], "*/")
			if k < 0 {
				return b.String()
			}
			i += k + 3
		case c == '/' && regexCanStart(b.String()):
			// A regex literal: up to the closing / outside a [class].
			class := false
			for i++; i < len(js) && js[i] != '\n'; i++ {
				if js[i] == '\\' {
					i++
				} else if js[i] == '[' {
					class = true
				} else if js[i] == ']' {
					class = false
				} else if js[i] == '/' && !class {
					break
				}
			}
			b.WriteString(`/x/`)
		case c == '"' || c == '\'':
			for i++; i < len(js) && js[i] != c && js[i] != '\n'; i++ {
				if js[i] == '\\' {
					i++
				}
			}
			b.WriteString(`""`)
		case c == '`' || (c == '}' && len(tmpl) > 0 && tmpl[len(tmpl)-1] == depth):
			if c == '}' {
				tmpl = tmpl[:len(tmpl)-1]
			}
			// Template text up to the closing ` or the next ${.
			for i++; i < len(js); i++ {
				if js[i] == '\\' {
					i++
				} else if js[i] == '`' {
					break
				} else if js[i] == '$' && i+1 < len(js) && js[i+1] == '{' {
					i++
					tmpl = append(tmpl, depth)
					break
				}
			}
			b.WriteString(` "" `)
		default:
			if c == '{' {
				depth++
			} else if c == '}' {
				depth--
			}
			b.WriteByte(c)
		}
	}
	return b.String()
}

// regexCanStart reports whether a / after this code starts a regex literal
// rather than a division.
func regexCanStart(code string) bool {
	code = strings.TrimRight(code, " \t\r\n")
	if code == "" {
		return true
	}
	if strings.ContainsRune("(,=:[!&|?{};+-*%<>~^", rune(code[len(code)-1])) {
		return true
	}
	return regexp.MustCompile(`\b(?:return|typeof|case|in|of)$`).MatchString(code)
}
