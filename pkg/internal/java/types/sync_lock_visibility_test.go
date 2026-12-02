// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/templates"
)

// #712, #1072: SpotBugs USO_UNSAFE_OBJECT_SYNCHRONIZATION (HIGH in the
// fleet's security job) reports a synchronized block whose lock object is
// visible outside its class. The generated Java has had three shapes of it:
//
//   - synchronized (Outer.this) from a nested class (CollectionRuntime's
//     Ring.this, #712);
//   - synchronized (field) on a field that is not private (MemberPort's and
//     StreamRotation's package-private sendLock, #1072);
//   - synchronized (local) in an anonymous or local class on a local or
//     parameter it captures, which javac makes a package-private val$local
//     field (MemberPort's leg in its listeners, #1072).
//
// Every embedded Java template is checked for all three. The security job's
// SpotBugs over the generated tree is the gate (security-exceptions.yaml
// accepts no USO); this is the floor that names the line before a build.
func TestJavaTemplatesSynchronizeOnPrivateLocks(t *testing.T) {
	err := fs.WalkDir(templates.FS, "java", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".java.tmpl") {
			return nil
		}
		src, err := templates.FS.ReadFile(path)
		if err != nil {
			return err
		}
		for _, f := range javaUnsafeSyncSites(string(src)) {
			t.Errorf("%s:%d: %s (SpotBugs USO_UNSAFE_OBJECT_SYNCHRONIZATION, #712, #1072)", path, f.line, f.why)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The checker itself, on each shape it must find and the ones it must not.
func TestJavaUnsafeSyncSites(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want []string
	}{
		{"private field", `class A { private final Object lock = new Object(); void f() { synchronized (lock) { } } }`, nil},
		{"package-private field", `class A { final Object lock = new Object(); void f() { synchronized (lock) { } } }`,
			[]string{"field lock is not private"}},
		{"package-private field through this", `class A { final Object lock = new Object(); void f() { synchronized (this.lock) { } } }`,
			[]string{"field lock is not private"}},
		{"inherited package-private field", `class A { abstract class S { final Object sendLock = new Object(); } class O extends S { void f() { synchronized (sendLock) { } } } }`,
			[]string{"field sendLock is not private"}},
		{"outer instance", `class A { class R { void f() { synchronized (A.this) { } } } }`,
			[]string{"A.this"}},
		{"local in a method", `class A { void f(Leg leg) { synchronized (leg) { } Object o = new Object(); synchronized (o) { } } }`, nil},
		{"local in a lambda", `class A { void f() { final Object l = new Object(); run(() -> { synchronized (l) { } }); } }`, nil},
		{"captured parameter in an anonymous class", `class A { void f(Leg leg) { start(new Listener<X>() { public void onClose() { synchronized (leg) { leg.closed = true; } } }, h); } }`,
			[]string{"captured leg"}},
		{"captured local in a local class", `class A { Iterator<X> f() { Leg leg = new Leg(); class It { void g() { synchronized (leg) { } } } return new It(); } }`,
			[]string{"captured leg"}},
		{"outer private field from a local class", `class A { private final Object lock = new Object(); Iterator<X> f() { class It { void g() { synchronized (lock) { } } } return new It(); } }`, nil},
		{"captured local in a returned anonymous class", `class A { L f(Leg leg) { return new L<X>() { public void onCancel() { synchronized (leg) { } } }; } }`,
			[]string{"captured leg"}},
		{"the anonymous class's own field", `class A { void f() { run(new Runnable() { private final Object m = new Object(); public void run() { synchronized (m) { } } }); } }`, nil},
		{"braces in strings, comments and template actions", `class A { // {
			private final Object lock = new Object(); /* } */ String s = "}{"; {{if .X}}{{end}} void f() { synchronized (lock) { } } }`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := javaUnsafeSyncSites(tc.src)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %d finding(s) %v", got, len(tc.want), tc.want)
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i].why, w) {
					t.Fatalf("finding %d: %q does not mention %q", i, got[i].why, w)
				}
			}
		})
	}
}

type javaSyncFinding struct {
	line int
	why  string
}

type javaScope struct {
	class bool            // a class body (named, local or anonymous), else a block
	names map[string]bool // what it declares; in a class body, true for a private field
}

var (
	javaTemplateAction = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	javaClassHeader    = regexp.MustCompile(`\b(class|interface|enum|record)\s+\w+`)
	javaAnonHeader     = regexp.MustCompile(`\bnew\s+[\w.]+\s*(<[^;]*>)?\s*\([^;]*\)\s*$`)
	javaControlHeader  = regexp.MustCompile(`^\s*(\}\s*)?(if|else|for|while|do|switch|try|catch|finally|synchronized)\b`)
	javaFieldDecl      = regexp.MustCompile(`^\s*((?:@\w+(?:\([^)]*\))?\s+)*(?:(?:public|protected|private|static|final|volatile|transient)\s+)*)[\w.]+(?:<[^=;()]*>)?(?:\[\])*\s+(\w+)\s*(?:=|$)`)
	javaLocalDecl      = regexp.MustCompile(`^\s*(?:final\s+)?([\w.]+)(?:<[^=;()]*>)?(?:\[\])*\s+(\w+)\s*(?:=|:|$)`)
	javaParamDecl      = regexp.MustCompile(`^\s*(?:final\s+)?[\w.]+(?:<[^()]*>)?(?:\[\])*(?:\.\.\.)?\s+(\w+)\s*$`)
	javaParamHeader    = regexp.MustCompile(`^\s*(\}\s*)?(for|catch)\b|->\s*$`)
	javaSyncHeader     = regexp.MustCompile(`\bsynchronized\s*\(([^()]*)\)\s*$`)
	javaSyncOperand    = regexp.MustCompile(`^\s*(?:this\.)?(\w+)\s*$`)
	javaOuterThis      = regexp.MustCompile(`^\s*(\w+)\.this\s*$`)
	javaWord           = regexp.MustCompile(`\w+`)
	javaParamSep       = regexp.MustCompile(`[,;:]`)
	javaNotAType       = map[string]bool{"return": true, "throw": true, "new": true, "else": true, "case": true, "assert": true, "yield": true, "package": true, "import": true}
)

// javaBlank removes what can hold a brace without being one (template
// actions, comments, string and character literals), keeping every newline so
// offsets keep their lines.
func javaBlank(src string) string {
	src = javaTemplateAction.ReplaceAllStringFunc(src, func(s string) string {
		return strings.Map(func(r rune) rune {
			if r == '\n' {
				return r
			}
			return ' '
		}, s)
	})
	b := []byte(src)
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '/':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		case b[i] == '/' && i+1 < len(b) && b[i+1] == '*':
			for ; i < len(b) && !(b[i] == '*' && i+1 < len(b) && b[i+1] == '/'); i++ {
				if b[i] != '\n' {
					b[i] = ' '
				}
			}
			if i+1 < len(b) {
				b[i], b[i+1] = ' ', ' '
				i++
			}
		case b[i] == '"' || b[i] == '\'':
			q := b[i]
			for i++; i < len(b) && b[i] != q && b[i] != '\n'; i++ {
				if b[i] == '\\' && i+1 < len(b) {
					b[i] = ' '
					i++
				}
				b[i] = ' '
			}
		}
	}
	return string(b)
}

// javaParams are the names a block's header declares: a method's, a catch's
// or a for's parameters, or a lambda's.
func javaParams(header string) []string {
	var names []string
	if i := strings.LastIndex(header, "->"); i >= 0 {
		return javaWord.FindAllString(header[:i], -1)
	}
	open, close := strings.Index(header, "("), strings.LastIndex(header, ")")
	if open < 0 || close < open {
		return nil
	}
	for _, seg := range javaParamSep.Split(header[open+1:close], -1) {
		if m := javaParamDecl.FindStringSubmatch(strings.SplitN(seg, "=", 2)[0]); m != nil {
			names = append(names, m[1])
		}
	}
	return names
}

// javaUnsafeSyncSites finds the synchronized blocks SpotBugs reports as
// USO_UNSAFE_OBJECT_SYNCHRONIZATION. It reads a template's Java by its braces,
// not a parser: enough for the generator's own formatting.
func javaUnsafeSyncSites(src string) []javaSyncFinding {
	text := javaBlank(src)
	lineAt := func(off int) int { return 1 + strings.Count(text[:off], "\n") }

	// Every field of the file and whether each is private: a nested class
	// reaches its superclass's field (another nested class's) by name.
	nonPrivateField := map[string]bool{}
	type syncSite struct {
		off      int
		operand  string
		captured bool // a local or parameter outside the nearest class body
		open     bool // a field of an enclosing class, not private
		unknown  bool // no enclosing declaration: an inherited field, say
	}
	var sites []syncSite
	var findings []javaSyncFinding

	stack := []*javaScope{{class: false, names: map[string]bool{}}}
	declare := func(stmt string) {
		top := stack[len(stack)-1]
		if top.class {
			if m := javaFieldDecl.FindStringSubmatch(stmt); m != nil && !javaNotAType[strings.Fields(stmt)[0]] {
				private := strings.Contains(m[1], "private")
				top.names[m[2]] = private
				if !private {
					nonPrivateField[m[2]] = true
				}
			}
			return
		}
		if m := javaLocalDecl.FindStringSubmatch(stmt); m != nil && !javaNotAType[m[1]] {
			top.names[m[2]] = false
		}
	}

	start := 0 // where the current statement or header begins
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case ';':
			declare(text[start:i])
			start = i + 1
		case '{':
			header := text[start:i]
			s := &javaScope{names: map[string]bool{}}
			switch {
			case javaClassHeader.MatchString(header) && !strings.Contains(header, "->"):
				s.class = true
			case javaAnonHeader.MatchString(header) && !javaControlHeader.MatchString(header):
				s.class = true
				// A field initialised with an anonymous class is still a field.
				declare(header[:strings.LastIndex(header, "new")])
			default:
				if m := javaSyncHeader.FindStringSubmatch(header); m != nil {
					off := start + strings.Index(header, "synchronized")
					if o := javaOuterThis.FindStringSubmatch(m[1]); o != nil {
						findings = append(findings, javaSyncFinding{lineAt(off), "synchronized (" + o[1] + ".this): the outer instance is visible outside the nested class"})
					} else if o := javaSyncOperand.FindStringSubmatch(m[1]); o != nil && o[1] != "this" {
						site := syncSite{off: off, operand: o[1], unknown: true}
						crossed := false
						for j := len(stack) - 1; j >= 0; j-- {
							if private, ok := stack[j].names[o[1]]; ok {
								site.unknown = false
								site.captured = crossed && !stack[j].class
								site.open = stack[j].class && !private
								break
							}
							if stack[j].class {
								crossed = true
							}
						}
						sites = append(sites, site)
					}
				} else if !javaControlHeader.MatchString(header) || javaParamHeader.MatchString(header) {
					for _, n := range javaParams(header) {
						s.names[n] = false
					}
				}
			}
			stack = append(stack, s)
			start = i + 1
		case '}':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			start = i + 1
		}
	}

	for _, s := range sites {
		switch {
		case s.captured:
			findings = append(findings, javaSyncFinding{lineAt(s.off), "synchronized (" + s.operand + ") on a captured " + s.operand + " in an anonymous or local class: javac makes it a package-private val$" + s.operand + " field"})
		case s.open || (s.unknown && nonPrivateField[s.operand]):
			findings = append(findings, javaSyncFinding{lineAt(s.off), "synchronized (" + s.operand + "): the field " + s.operand + " is not private"})
		}
	}
	return findings
}
