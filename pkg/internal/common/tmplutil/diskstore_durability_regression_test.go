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

// AP-16 (tacplus#1295): a sync failure on a path that leads to an
// acknowledgement fails the write. These are the forms of a sync whose failure
// is swallowed: discarded, unchecked, or caught by an empty handler.
var diskstoreSwallowedSyncRe = regexp.MustCompile(strings.Join([]string{
	`_\s*=\s*[\w.]+\.Sync\(\)|(?m:^[ \t]*(?:defer[ \t]+)?[\w.]+\.Sync\(\)[ \t]*(?://[^\n]*)?$)`,                                     // Go
	`let\s+_\s*=\s*[\w.]+\.sync_(?:all|data)\(\)|\.sync_(?:all|data)\(\)\s*(?:\.ok\(\))?\s*;|drop\([\w.]+\.sync_(?:all|data)\(\)\)`, // Rust
	`\.force\((?:true|false)\);[^{}]*\}\s*catch\s*\([^)]*\)\s*\{(?:\s*//[^\n]*)*\s*\}`,                                              // Java
	`os\.fsync\((?:[^()]|\([^()]*\))*\)(?:\s*finally:\s*os\.close\([^)]*\))?\s*except[^:\n]*:\s*(?:#[^\n]*\s*)*pass\b`,              // Python
	`fs\.fsyncSync\((?:[^()]|\([^()]*\))*\);[^{}]*\}\s*catch\s*(?:\([^)]*\))?\s*\{(?:\s*//[^\n]*)*\s*\}`,                            // TypeScript
}, "|"))

// diskstoreBestEffortSync is each language's one best-effort directory sync, in
// its fsutil: run after a rename (the commit point of an atomic replace), never
// on an append. Its swallowed sync is the only one allowed, once, inside it.
var diskstoreBestEffortSync = map[string]string{
	"go/chassis/diskstore/fsutil.go.tmpl":         "func syncDir(dir string) {",
	"java/chassis/diskstore/FsUtil.java.tmpl":     "static void syncDir(Path dir) {",
	"python/chassis/diskstore/fsutil.py.tmpl":     "def _sync_dir(directory: str) -> None:",
	"rust/chassis/diskstore/src/fsutil.rs.tmpl":   "fn sync_dir(dir: &Path) {",
	"typescript/chassis/diskstore/fsutil.ts.tmpl": "function syncDir(dir: string): void {",
}

// An append log makes a new file's directory entry durable with the strict
// directory sync, never the best-effort one: its first acknowledged line would
// otherwise be lost with the entry.
var diskstoreAppendLogSync = map[string]struct{ strict, bestEffort *regexp.Regexp }{
	"go/chassis/diskstore/appendlog.go.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*if err := syncDirStrict\(dir\); err != nil \{$`),
		regexp.MustCompile(`\bsyncDir\(`),
	},
	"java/chassis/diskstore/AppendLog.java.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*FsUtil\.syncDirStrict\(dir\.toRealPath\(\)\);$`),
		regexp.MustCompile(`FsUtil\.syncDir\(|FsUtil::syncDir\b`),
	},
	"rust/chassis/diskstore/src/appendlog.rs.tmpl": {
		regexp.MustCompile(`(?m)^[^/\n]*sync_dir_strict\(dir\)\?;$`),
		regexp.MustCompile(`\bsync_dir\(`),
	},
}

// diskstoreTestTemplateRe matches the test templates, which may sync however
// they like.
var diskstoreTestTemplateRe = regexp.MustCompile(`(_test\.go|Test\.java)\.tmpl$`)

func TestDiskstoreTemplatesNeverSwallowASyncOnAnAppend(t *testing.T) {
	root := filepath.Join("..", "..", "..", "templates")
	dirs, err := filepath.Glob(filepath.Join(root, "*", "chassis", "diskstore"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 5 {
		t.Fatalf("found chassis/diskstore templates for %d languages, want 5: update diskstoreBestEffortSync", len(dirs))
	}
	seen := map[string]bool{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || diskstoreTestTemplateRe.MatchString(path) {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			src := string(data)
			// A Rust module's tests sit in the module, after its code.
			if i := strings.Index(src, "#[cfg(test)]\nmod tests"); i >= 0 {
				src = src[:i]
			}
			matches := diskstoreSwallowedSyncRe.FindAllStringIndex(src, -1)
			if helper, ok := diskstoreBestEffortSync[rel]; ok {
				seen[rel] = true
				at := strings.Index(src, helper)
				if at < 0 || strings.Count(src, helper) != 1 {
					t.Errorf("%s: want exactly one best-effort directory sync %q", rel, helper)
				} else if len(matches) == 1 && matches[0][0] > at && matches[0][0]-at < 400 {
					matches = nil
				}
			}
			for _, m := range matches {
				t.Errorf("%s swallows a sync failure (%q): a sync on a path that leads to an acknowledgement must fail the write (AP-16, tacplus#1295)",
					rel, src[m[0]:m[1]])
			}
			if want, ok := diskstoreAppendLogSync[rel]; ok {
				seen[rel] = true
				if !want.strict.MatchString(src) {
					t.Errorf("%s no longer matches %s: a new file's directory entry must be synced strictly", rel, want.strict)
				}
				if m := want.bestEffort.FindString(src); m != "" {
					t.Errorf("%s calls the best-effort directory sync (%q) on an append", rel, m)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel := range diskstoreBestEffortSync {
		if !seen[rel] {
			t.Errorf("%s was not checked: the template moved", rel)
		}
	}
	for rel := range diskstoreAppendLogSync {
		if !seen[rel] {
			t.Errorf("%s was not checked: the template moved", rel)
		}
	}
}

// AP-17 (tacplus#1295): a redo log drops an unterminated last line when it
// opens (the active log and the temp log) and after it promotes a baseline, as
// the append log does. The Go, Java, Python and Rust behaviour is tested in each
// language; the TypeScript chassis/diskstore is not emitted by any target, so no
// build runs it, and this pins its calls instead.
var redologDropsTornTail = map[string][]*regexp.Regexp{
	"go/chassis/diskstore/redolog.go.tmpl": {
		regexp.MustCompile(`(?m)^\tif err := redoDropTornTail\(active\); err != nil \{$`),
		regexp.MustCompile(`(?m)^\tif err := redoDropTornTail\(sibling\(active, "\.temp"\)\); err != nil \{$`),
	},
	"java/chassis/diskstore/RedoLog.java.tmpl": {
		regexp.MustCompile(`(?m)^ {12}dropTornTail\(active\);$`),
		regexp.MustCompile(`(?m)^ {12}dropTornTail\(FsUtil\.sibling\(active, "\.temp"\)\);$`),
		regexp.MustCompile(`(?m)^ {16}FsUtil\.promote\(building, active\);\n {16}dropTornTail\(active\);$`),
	},
	"python/chassis/diskstore/redolog.py.tmpl": {
		regexp.MustCompile(`(?m)^ {8}_drop_torn_tail\(active\)$`),
		regexp.MustCompile(`(?m)^ {8}_drop_torn_tail\(active \+ "\.temp"\)$`),
		regexp.MustCompile(`(?m)^ {16}promote\(building, self\._active\)\n {16}_drop_torn_tail\(self\._active\)$`),
	},
	"rust/chassis/diskstore/src/redolog.rs.tmpl": {
		regexp.MustCompile(`(?m)^ {8}drop_torn_tail_at\(&active\)\?;$`),
		regexp.MustCompile(`(?m)^ {8}drop_torn_tail_at\(&sibling\(&active, "\.temp"\)\)\?;$`),
		regexp.MustCompile(`(?m)^ {12}promote\(&building, &self\.active\)\?;\n {12}drop_torn_tail_at\(&self\.active\)\?;$`),
	},
	"typescript/chassis/diskstore/redolog.ts.tmpl": {
		regexp.MustCompile(`(?m)^ {4}dropTornTail\(active\);$`),
		regexp.MustCompile(`(?m)^ {4}dropTornTail\(sibling\(active, '\.temp'\)\);$`),
		regexp.MustCompile(`(?m)^ {6}promote\(building, this\.active\);\n {6}dropTornTail\(this\.active\);$`),
	},
}

func TestRedoLogTemplatesDropATornLastLine(t *testing.T) {
	root := filepath.Join("..", "..", "..", "templates")
	for rel, wants := range redologDropsTornTail {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !want.Match(data) {
				t.Errorf("%s no longer matches %s: a torn last line would fail restore, or glue the next append onto it (AP-17, tacplus#1295)", rel, want)
			}
		}
	}
}
