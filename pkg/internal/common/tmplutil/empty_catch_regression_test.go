// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tmplutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// AP-21 (tacplus#1295): generated code that catches a broad exception and does
// nothing with it drops whatever failed without a word. The generated Java JSON
// helpers did this for every enum, message and map element, so state read back
// lost rows with no error. This matches a broad catch with an empty body in
// Java and a broad except that only passes in Python.
var emptyBroadCatchRe = regexp.MustCompile(
	`catch\s*\(\s*(?:final\s+)?(?:Exception|Throwable|RuntimeException)\s+\w+\s*\)\s*\{\s*\}` +
		`|except(?:\s+(?:Exception|BaseException)(?:\s+as\s+\w+)?)?\s*:\s*pass\b`)

// emptyBroadCatchAllowed is every empty broad catch the generators and
// templates may hold, with the reason it loses nothing. The count is exact: a
// new one must be added here with its reason, or fixed.
var emptyBroadCatchAllowed = map[string]struct {
	count  int
	reason string
}{
	"internal/java/types/servicewrapper_gen.go":                     {4, "closing a change iterator once its stream has ended"},
	"internal/java/types/w2sclient_gen.go":                          {1, "sending the complete frame on a socket that is being closed"},
	"internal/python/types/utils.go":                                {4, "trying each base64 variant in turn; input no variant decodes raises"},
	"templates/java/chassis/collection/CollectionRuntime.java.tmpl": {1, "closing a change iterator once its stream has ended"},
	"templates/java/types/ServiceManager.java.tmpl":                 {7, "completing or cancelling a stream that has already ended or failed"},
	"templates/java/types/statewrapper.java.tmpl":                   {1, "cancelling the watch calls of a state client that is closing"},
	"templates/java/types/w2sclient.java.tmpl":                      {1, "sending the close frame on a socket that is being closed"},
	"templates/python/chassis/key/key.py.tmpl":                      {6, "trying each key format in turn; a key no format parses raises"},
}

func TestGeneratorsAndTemplatesHoldNoNewEmptyBroadCatch(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	found := map[string]int{}
	for _, top := range []string{"internal", "templates"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") ||
				!(strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".tmpl")) {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if n := len(emptyBroadCatchRe.FindAll(data, -1)); n > 0 {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				found[filepath.ToSlash(rel)] = n
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel, n := range found {
		if allowed := emptyBroadCatchAllowed[rel]; n != allowed.count {
			t.Errorf("%s holds %d empty broad catches, %d allowed: an error caught and ignored drops what failed without a word (AP-21, tacplus#1295); propagate it, or add the file here with the reason it loses nothing", rel, n, allowed.count)
		}
	}
	for rel, allowed := range emptyBroadCatchAllowed {
		if _, ok := found[rel]; !ok {
			t.Errorf("%s no longer holds its %d allowed empty broad catches (%s): remove it from emptyBroadCatchAllowed", rel, allowed.count, allowed.reason)
		}
	}
}
