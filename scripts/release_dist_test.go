// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// releaseDist runs release-dist.sh from the repository root with args and
// extra environment, and returns its output and error.
func releaseDist(t *testing.T, env []string, args ...string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("release-dist.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// The assets a release publishes are the ones `tacplus upgrade` and
// `tacplus pin` download (cmd/upgrade platformBinary: one per platform it
// supports) and checksums.txt, named as release.yml named them.
func TestReleaseDistAssets(t *testing.T) {
	cases := []struct {
		tag  string
		want []string
	}{
		{"v2.9.0", []string{
			"tacplus-2-9-0-linux-amd64", "tacplus-2-9-0-linux-arm64",
			"tacplus-2-9-0-darwin-amd64", "tacplus-2-9-0-darwin-arm64",
			"tacplus-2-9-0-windows-amd64.exe", "tacplus-2-9-0-windows-arm64.exe",
			"checksums.txt",
		}},
		// A pre-release keeps its suffix in the patch part, as release.yml did.
		{"v2.9.0-rc.1", []string{
			"tacplus-2-9-0-rc.1-linux-amd64", "tacplus-2-9-0-rc.1-linux-arm64",
			"tacplus-2-9-0-rc.1-darwin-amd64", "tacplus-2-9-0-rc.1-darwin-arm64",
			"tacplus-2-9-0-rc.1-windows-amd64.exe", "tacplus-2-9-0-rc.1-windows-arm64.exe",
			"checksums.txt",
		}},
	}
	for _, c := range cases {
		out, err := releaseDist(t, nil, "--assets", c.tag)
		if err != nil {
			t.Fatalf("release-dist.sh --assets %s: %v\n%s", c.tag, err, out)
		}
		if got := strings.Fields(out); strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("release-dist.sh --assets %s:\n got %v\nwant %v", c.tag, got, c.want)
		}
	}
}

func TestReleaseDistRefusesNonReleaseTag(t *testing.T) {
	for _, tag := range []string{"main", "v2.9", "2.9.0", "v2.9.0/x", ""} {
		if out, err := releaseDist(t, nil, "--assets", tag); err == nil {
			t.Errorf("release-dist.sh --assets %q: want a refusal, got\n%s", tag, out)
		}
	}
}

// A release's assets are only what its run builds: a leftover in the output
// directory would be published and summed with them.
func TestReleaseDistRefusesNonEmptyOut(t *testing.T) {
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "stale"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, err := releaseDist(t, []string{"RELEASE_DIST_TARGETS=linux/amd64"}, "v9.8.7", out); err == nil || !strings.Contains(msg, "not empty") {
		t.Errorf("release-dist.sh into a non-empty directory: want a refusal, got %v\n%s", err, msg)
	}
}

// One platform built for real (RELEASE_DIST_TARGETS, the host's, so the
// binary runs): its name, its stamped version and commit, and checksums.txt
// in sha256sum's format, which `tacplus upgrade` and the looper check.
func TestReleaseDistBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the compiler")
	}
	out := t.TempDir()
	target := runtime.GOOS + "/" + runtime.GOARCH
	if msg, err := releaseDist(t, []string{"RELEASE_DIST_TARGETS=" + target}, "v9.8.7", out); err != nil {
		t.Fatalf("release-dist.sh v9.8.7: %v\n%s", err, msg)
	}
	name := "tacplus-9-8-7-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != "checksums.txt "+name {
		t.Fatalf("dist holds %v, want [checksums.txt %s]", got, name)
	}

	bin, err := os.ReadFile(filepath.Join(out, name))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(bin)
	sums, err := os.ReadFile(filepath.Join(out, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]) + "  " + name + "\n"; string(sums) != want {
		t.Errorf("checksums.txt is %q, want %q", sums, want)
	}

	head, err := exec.Command("git", "-C", "..", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	version, err := exec.Command(filepath.Join(out, name), "version").CombinedOutput()
	if err != nil {
		t.Fatalf("%s version: %v\n%s", name, err, version)
	}
	if want := "tacplus version 9.8.7 (commit " + strings.TrimSpace(string(head))[:8] + ")"; strings.TrimSpace(string(version)) != want {
		t.Errorf("%s version prints %q, want %q", name, strings.TrimSpace(string(version)), want)
	}
}
