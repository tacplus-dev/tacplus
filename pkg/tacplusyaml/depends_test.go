// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"strings"
	"testing"
)

func TestCheckDepends(t *testing.T) {
	for _, ok := range [][]string{nil, {"llmproxy"}, {"llmproxy", "weather@1.2"}, {"a-b_c@10.0"}} {
		if err := CheckDepends(ok); err != nil {
			t.Errorf("CheckDepends(%v) = %v, want pass", ok, err)
		}
	}
	for _, bad := range [][]string{{"llmproxy@1.2.3"}, {"LlmProxy"}, {"llmproxy", "llmproxy@1.0"}, {""}, {"llmproxy.LlmProxy"}} {
		if err := CheckDepends(bad); err == nil {
			t.Errorf("CheckDepends(%v) passed, want error", bad)
		}
	}
	if n, v := SplitDepend("weather@1.2"); n != "weather" || v != "1.2" {
		t.Errorf("SplitDepend = %q %q", n, v)
	}
	if n, v := SplitDepend("llmproxy"); n != "llmproxy" || v != "" {
		t.Errorf("SplitDepend = %q %q", n, v)
	}
}

func TestGenerationDependsUnionsTestDependsOnce(t *testing.T) {
	c := &Config{Depends: []string{"eventbus"}, TestDepends: []string{"letsencrypt", "eventbus@1.2"}}
	got := c.GenerationDepends()
	if len(got) != 2 || got[0] != "eventbus" || got[1] != "letsencrypt" {
		t.Fatalf("GenerationDepends = %v", got)
	}
}

// A dependency followed at main is name@main: it has no floor (a main
// contract is at or past every line), and one name is never both at main and
// at a line, in depends and test-depends together.
func TestCheckDependsAtMain(t *testing.T) {
	if err := CheckDepends([]string{"kernel@main", "eventbus", "opa@0.3"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"kernel@master"}, {"kernel@main-0123"}, {"kernel@MAIN"}} {
		if err := CheckDepends(bad); err == nil {
			t.Errorf("CheckDepends(%v) passed, want error", bad)
		}
	}
	for _, both := range [][]string{{"kernel@main", "kernel@0.2"}, {"kernel", "kernel@main"}} {
		if err := CheckDepends(both); err == nil || !strings.Contains(err.Error(), "never both") {
			t.Errorf("CheckDepends(%v) = %v, want the main-or-line refusal", both, err)
		}
	}
	if err := CheckDepends([]string{"kernel@main", "kernel@main"}); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("a name twice at main: %v", err)
	}
	if n, v := SplitDepend("kernel@main"); n != "kernel" || v != "" {
		t.Errorf("SplitDepend(kernel@main) = %q %q, want kernel and no floor", n, v)
	}
	if !DependsOnMain(" kernel@main ") || DependsOnMain("kernel") || DependsOnMain("kernel@0.2") {
		t.Error("DependsOnMain must hold for name@main alone")
	}
}
