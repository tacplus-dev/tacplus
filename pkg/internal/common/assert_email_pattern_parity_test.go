// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// assertEmailPattern is the regular expression the per-field (spec.assert_email)
// validator of Rust, Python, Java and TypeScript checks a value against. Go's
// emitter calls utils.ValidateAssertEmail, whose pattern is another one
// (PROPOSALS.md, "assert_email: Go's pattern differs").
//
// TypeScript inlined /^[^\s@]+@[^\s@]+\.[^\s@]+$/ instead: a different language
// (it accepted "a@b.c" and "!@!.!", the others refuse both) and a polynomial
// ReDoS, since '.' is in both classes around `\.` (CodeQL js/polynomial-redos on
// generated/, tacplus#1238). In this pattern the class after `\.` holds no '.',
// so a backtracking engine's scan from each split stops at the next '.'.
const assertEmailPattern = `^[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}$`

// TestAssertEmailPatternParity reads the pattern out of each emitter as it
// reaches the generated source and requires the same one everywhere.
func TestAssertEmailPatternParity(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(src)
	}
	extract := func(lang, src, expr string) string {
		t.Helper()
		m := regexp.MustCompile(expr).FindStringSubmatch(src)
		if m == nil {
			t.Fatalf("%s: no assert_email pattern matches %s", lang, expr)
		}
		return m[1]
	}

	got := map[string]string{}

	// Rust and Python: templates, raw strings.
	got["rust"] = extract("rust", read("../../templates/rust/types/validation_helpers.rs.tmpl"),
		`(?s)fn validate_email\(.*?Regex::new\(r"([^"]*)"\)`)
	got["python"] = extract("python", read("../../templates/python/types/validation.py.tmpl"),
		`EMAIL_PATTERN = re\.compile\(r'([^']*)'\)`)

	// Java: a Go string literal holding a Java string literal.
	javaLine := extract("java", read("../java/types/utils.go"),
		`(?s)EMAIL_PATTERN = Pattern\.compile\(\\n"\)\s*b\.WriteString\(("(?:[^"\\]|\\.)*")\)`)
	javaSrc, err := strconv.Unquote(javaLine)
	if err != nil {
		t.Fatalf("java: unquote %s: %v", javaLine, err)
	}
	javaLit := strings.TrimSpace(javaSrc)
	javaLit = javaLit[:strings.LastIndex(javaLit, `"`)+1]
	if got["java"], err = strconv.Unquote(javaLit); err != nil {
		t.Fatalf("java: unquote %s: %v", javaLit, err)
	}

	// TypeScript: a regex literal in an fmt.Fprintf format, so '%' is "%%". Both
	// the scalar and the repeated branch.
	tsSrc := read("../typescript/types/validation.go")
	tsAll := regexp.MustCompile(`const emailRegex = /(.*)/;`).FindAllStringSubmatch(tsSrc, -1)
	if len(tsAll) != 2 {
		t.Fatalf("typescript: want the scalar and the repeated emailRegex, found %d", len(tsAll))
	}
	for i, m := range tsAll {
		got["typescript#"+strconv.Itoa(i)] = strings.ReplaceAll(m[1], "%%", "%")
	}

	for lang, p := range got {
		if p != assertEmailPattern {
			t.Errorf("%s: assert_email pattern %q, want %q", lang, p, assertEmailPattern)
		}
	}
}

// TestAssertEmailPatternLanguage pins what the shared pattern accepts, the
// cases where TypeScript's former pattern disagreed included.
func TestAssertEmailPatternLanguage(t *testing.T) {
	re := regexp.MustCompile(assertEmailPattern)
	for s, want := range map[string]bool{
		"user@example.com":         true,
		"first.last+tag@sub.ex.io": true,
		"a_b%c@x-y.example.org":    true,
		"not-an-email":             false,
		"a@b.c":                    false,
		"a@localhost":              false,
		"!@!.!":                    false,
		"a b@example.com":          false,
		"a@exa mple.com":           false,
		"a@b@example.com":          false,
		"user@example.com\n":       false,
	} {
		if re.MatchString(s) != want {
			t.Errorf("%q: match %v, want %v", s, !want, want)
		}
	}
}
