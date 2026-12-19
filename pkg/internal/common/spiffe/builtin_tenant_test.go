// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package spiffe

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/templates"
)

// builtInTenant matches source naming People as a tenant or a reserved tag:
// the literal, its constants, its namespace, or a config key pinning it.
// Case-sensitive: "People" in prose is not a tenant. (The retired tid
// 00000001 is not matched: chassis tests use it as a well-formed tid shape,
// and the reserved range is kernel's policy, scanned there.)
var builtInTenant = regexp.MustCompile("[\"'`]people[\"'`]|(?i:people_?segment)|tenants/people" +
	"|\\b(tenant|pinned_tenant):\\s*people\\b")

// No tenant is built into the generated chassis (kernel#142; AP-2 in
// tacplus-dev/tacplus#1295). Which tenants exist, a personal identity tenant
// included, is the deployment's declaration in kernel's config, so the SPIFFE
// grammar treats every tenant name alike: no reserved tag is legal as one, and
// none is exempted. Every template, in every language, is checked, so a carve-out
// cannot come back in a port this test does not name.
func TestNoTemplateNamesABuiltInTenant(t *testing.T) {
	checked := 0
	err := fs.WalkDir(templates.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		src, err := templates.FS.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		if loc := builtInTenant.FindIndex(src); loc != nil {
			t.Errorf("%s names a built-in tenant: %q", path, src[loc[0]:loc[1]])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no templates checked")
	}
}

// Nor into tacplus's own sources: its non-test Go and proto under cmd/ and
// pkg/ (the templates are checked above).
func TestNoSourceNamesABuiltInTenant(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..")
	checked := 0
	for _, dir := range []string{"cmd", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "templates" || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, "_test.go") || !(strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".proto")) {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			checked++
			for _, m := range builtInTenant.FindAll(src, -1) {
				t.Errorf("%s names a built-in tenant: %q", path, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked < 100 {
		t.Fatalf("checked %d sources", checked)
	}
}

// "people" is an ordinary identifier, not a reserved tag: the /people/<pid>
// device root it once separated is retired (tacplus#131).
func TestPeopleIsNotAReservedTag(t *testing.T) {
	if ReservedTagSet()["people"] {
		t.Fatal(`"people" must not be a reserved tag`)
	}
}
