// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// generatedValidation is Validation.java as generateValidators writes it.
func generatedValidation(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := generateValidators(dir, &tactype.Config{JavaPackageBase: "com.example"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "src", "main", "java", "com", "example", "utils", "Validation.java"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The JDK calls whose frame OpenJML does not know sit each alone in a method
// ESC assumes (skipesc), and those are exactly javaJdkAssumptions, each listed
// in Validation.java's header with why it holds (#1169). No other Validation
// method makes such a call itself: it calls the assumption.
func TestJavaJdkAssumptionsAreListedAndAlone(t *testing.T) {
	code := generatedValidation(t)
	var skipped []string
	for _, m := range regexp.MustCompile(`    //@ assignable \\nothing;\n    //@ skipesc\n    (?:public|private) static [\w\[\]]+ (\w+)\(`).FindAllStringSubmatch(code, -1) {
		skipped = append(skipped, m[1])
	}
	body := code[strings.Index(code, "public final class Validation"):]
	if n := strings.Count(body, "skipesc"); n != len(skipped) {
		t.Errorf("%d skipesc in Validation.java, %d of them on an assumption specified assignable \\nothing", n, len(skipped))
	}
	var want []string
	header := code[:strings.Index(code, "public final class Validation")]
	for _, a := range javaJdkAssumptions {
		want = append(want, a.Name)
		if !strings.Contains(header, " *   "+a.Name+": "+a.JDK+". Holds because "+a.Why+".\n") {
			t.Errorf("Validation.java's header does not list %s", a.Name)
		}
		// One statement: the JDK call it stands for.
		if body := strings.TrimSpace(a.Code[strings.Index(a.Code, "{")+1 : strings.LastIndex(a.Code, "}")]); strings.Count(body, ";") != 1 || !strings.HasPrefix(body, "return ") {
			t.Errorf("%s does more than the JDK call: %q", a.Name, body)
		}
	}
	if strings.Join(skipped, ",") != strings.Join(want, ",") {
		t.Errorf("skipesc methods %v, want javaJdkAssumptions %v", skipped, want)
	}

	// Outside the assumptions, Validation makes none of their JDK calls.
	rest := body
	for _, a := range javaJdkAssumptions {
		rest = strings.Replace(rest, a.Code, "", 1)
	}
	rest = regexp.MustCompile(`(?m)^\s*//.*\n`).ReplaceAllString(rest, "") // the comments name them
	for _, call := range []string{".matcher(", "InetAddress.getByName(", "Base64.get", "Paths.get(", "System.currentTimeMillis("} {
		if strings.Contains(rest, call) {
			t.Errorf("Validation.java calls %s outside its JDK assumptions", call)
		}
	}
}
