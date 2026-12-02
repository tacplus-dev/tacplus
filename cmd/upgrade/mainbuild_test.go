// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/buildinfo"
)

// fakeSource makes a git repository shaped like tacplus's (its module path,
// pkg/buildinfo, the spec package `go generate` runs in) whose binary prints
// the version and commit it was stamped with, and returns its URL and the
// commit of its head.
func fakeSource(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module github.com/tacplus-dev/tacplus\n\ngo 1.21\n",
		"main.go": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"github.com/tacplus-dev/tacplus/pkg/buildinfo\"\n)\n\n" +
			"func main() { fmt.Println(buildinfo.Version, buildinfo.GitSha) }\n",
		"pkg/buildinfo/buildinfo.go":          "package buildinfo\n\nvar (\n\tVersion = \"0.0.0\"\n\tGitSha  = \"local\"\n\tBuildID = \"local\"\n)\n",
		"pkg/internal/proto/spec/generate.go": "package spec\n\n//go:generate sh -c \"echo generated > generated.txt\"\n",
	}
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-qm", "main")
	return "file://" + dir, strings.TrimSpace(git(t, dir, "rev-parse", "HEAD"))
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// A main build is built from source at its commit, stamped main-<12 hex>
// and the commit.
func TestBuildMain(t *testing.T) {
	url, commit := fakeSource(t)
	old := mainSourceURL
	mainSourceURL = url
	t.Cleanup(func() { mainSourceURL = old })

	out := filepath.Join(t.TempDir(), "tacplus")
	if err := buildMain(commit, out); err != nil {
		t.Fatal(err)
	}
	got, err := exec.Command(out).Output()
	if err != nil {
		t.Fatal(err)
	}
	if want := "main-" + commit[:12] + " " + commit + "\n"; string(got) != want {
		t.Fatalf("the main build prints %q, want %q", got, want)
	}
}

// A commit the source does not have is refused, and nothing is written.
func TestBuildMain_UnknownCommit(t *testing.T) {
	url, _ := fakeSource(t)
	old := mainSourceURL
	mainSourceURL = url
	t.Cleanup(func() { mainSourceURL = old })

	out := filepath.Join(t.TempDir(), "tacplus")
	if err := buildMain(strings.Repeat("3", 40), out); err == nil {
		t.Fatal("buildMain of a commit the source lacks succeeded")
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("a failed main build wrote its output")
	}
}

// upgrade's default for a running main build is main again, and a release
// build's stays its line.
func TestUpgradeTarget(t *testing.T) {
	old := buildinfo.Version
	t.Cleanup(func() { buildinfo.Version = old })
	for _, c := range []struct{ running, flag, want string }{
		{"main-0123456789ab", "", "main"},
		{"main-0123456789ab", "2.8", "2.8"},
		{"2.8.1", "", ""},
		{"2.8.1", "main", "main"},
	} {
		buildinfo.Version = c.running
		if got := upgradeTarget(c.flag); got != c.want {
			t.Errorf("upgradeTarget(%q) running %s = %q, want %q", c.flag, c.running, got, c.want)
		}
	}
}
