// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSecurityTooling: the root security-tooling.yaml (tacplus#1238: the CI
// images' Dockerfiles under images/, whose Trivy misconfigurations and base
// images the build pipeline's security checks report as CI tooling) is in
// exactly the form the scanner (tacplus-dev/looper's looper-scan) accepts, else
// the build fails on the file before any finding: a list `paths:` of entries
// with exactly path, reason and decided_by, no inline comments, each path a
// relative glob that names at least one file of the checkout (a path naming
// none fails the scan too).
func TestSecurityTooling(t *testing.T) {
	data, err := os.ReadFile("../security-tooling.yaml")
	if err != nil {
		t.Fatalf("security-tooling.yaml: %v", err)
	}
	var (
		seen    bool
		entries []map[string]string
		cur     map[string]string
	)
	for i, line := range strings.Split(string(data), "\n") {
		n := i + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if line == "paths:" {
			seen = true
			continue
		}
		m := exceptionKey.FindStringSubmatch(line)
		if !seen || m == nil {
			t.Fatalf("security-tooling.yaml:%d: not a paths entry: %q", n, line)
		}
		if m[1] == "  - " {
			cur = map[string]string{}
			entries = append(entries, cur)
		} else if cur == nil {
			t.Fatalf("security-tooling.yaml:%d: a field before its entry: %q", n, line)
		}
		if _, dup := cur[m[2]]; dup {
			t.Fatalf("security-tooling.yaml:%d: key %q twice in one entry", n, m[2])
		}
		cur[m[2]] = strings.Trim(strings.TrimSpace(m[3]), `"'`)
	}
	if len(entries) == 0 {
		t.Fatal("security-tooling.yaml: no entries (delete the file instead)")
	}
	paths := map[string]bool{}
	for _, e := range entries {
		if len(e) != 3 || e["path"] == "" || e["reason"] == "" || e["decided_by"] == "" {
			t.Errorf("tooling path %q: needs exactly path, reason and decided_by, has %v", e["path"], e)
			continue
		}
		p := e["path"]
		if paths[p] {
			t.Errorf("tooling path %q: listed twice", p)
		}
		paths[p] = true
		if filepath.IsAbs(p) {
			t.Errorf("tooling path %q: not a path of the checkout (absolute)", p)
			continue
		}
		for _, el := range strings.Split(p, "/") {
			if el == "." || el == ".." {
				t.Errorf("tooling path %q: not a path of the checkout (a . or .. element)", p)
			}
		}
		matches, err := filepath.Glob(filepath.Join("..", p))
		if err != nil {
			t.Errorf("tooling path %q: not a glob: %v", p, err)
			continue
		}
		files := 0
		for _, m := range matches {
			if st, err := os.Stat(m); err == nil && !st.IsDir() {
				files++
			}
		}
		if files == 0 {
			t.Errorf("tooling path %q names no file of the checkout (the scanner fails on it)", p)
		}
	}
}
