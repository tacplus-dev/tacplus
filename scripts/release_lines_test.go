// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// releaseLines runs release-lines.sh in a fixture repository holding
// release/1.0 (first released two years ago), release/2.0 to release/2.2
// (released this year), release/2.3 (no release yet) and release/notes (no
// line), with retired as its release-lines.yaml ("" for none). It returns the
// lines the script prints and what it says of the others.
func releaseLines(t *testing.T, retired string) ([]string, string) {
	t.Helper()
	script, err := filepath.Abs("release-lines.sh")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	git := func(date time.Time, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		d := date.UTC().Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x",
			"GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	now := time.Now()
	git(now, "init", "-q", "-b", "main")
	release := func(line string, first time.Time, tags ...string) {
		t.Helper()
		git(first, "commit", "-q", "--allow-empty", "-m", line)
		for _, tag := range tags {
			git(first, "tag", tag)
		}
		git(first, "update-ref", "refs/remotes/origin/release/"+line, "HEAD")
	}
	release("1.0", now.AddDate(-2, 0, 0), "v1.0.0", "v1.0.1")
	release("2.0", now.AddDate(0, -6, 0), "v2.0.1", "v2.0.2")
	release("2.1", now.AddDate(0, -5, 0), "v2.1.0")
	release("2.2", now.AddDate(0, -1, 0), "v2.2.0-rc.1", "v2.2.0")
	release("2.3", now, "v2.3.0-rc.1")
	release("notes", now)
	if retired != "" {
		if err := os.WriteFile(filepath.Join(repo, "release-lines.yaml"), []byte(retired), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", script)
	cmd.Dir = repo
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("release-lines.sh: %v\n%s", err, stderr.String())
	}
	return strings.Fields(stdout.String()), stderr.String()
}

// The supported lines (docs/VERSIONING.md, Backports): every release/X.Y
// whose first release is under twelve months old, less the lines main's
// release-lines.yaml retired early (#1151). A line with no release yet is
// supported: it is about to have one.
func TestReleaseLines(t *testing.T) {
	for _, tc := range []struct {
		name, retired string
		want          []string
		says          []string
	}{
		{
			name: "no release-lines.yaml",
			want: []string{"release/2.0", "release/2.1", "release/2.2", "release/2.3"},
			says: []string{"release/1.0: out of support (first release v1.0.0)"},
		},
		{
			name: "lines retired early",
			retired: `# The release lines retired before their year.
retired:
  release/2.0: "2026-12-01, Jody: nothing runs this line"
  release/2.1: "2026-12-01, Jody: nothing runs this line"
  release/1.0: "2026-12-01, Jody: nothing runs this line"
`,
			want: []string{"release/2.2", "release/2.3"},
			says: []string{
				"release/2.0: retired (release-lines.yaml: 2026-12-01, Jody: nothing runs this line)",
				"release/2.1: retired (release-lines.yaml: ",
				"release/1.0: retired (release-lines.yaml: ",
			},
		},
		{
			name:    "an empty retired list",
			retired: "retired: {}\n",
			want:    []string{"release/2.0", "release/2.1", "release/2.2", "release/2.3"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, says := releaseLines(t, tc.retired)
			if strings.Join(got, " ") != strings.Join(tc.want, " ") {
				t.Errorf("lines %q, want %q\n%s", got, tc.want, says)
			}
			for _, s := range tc.says {
				if !strings.Contains(says, s) {
					t.Errorf("stderr lacks %q:\n%s", s, says)
				}
			}
		})
	}
}

// What walks the supported lines takes them from release-lines.sh, never
// from a list or a cutoff of its own (#1151): the fix looper's backports.
// images.yml's line rebuild still keeps its twelve-month cutoff until a run
// with the workflows permission moves it (docs/VERSIONING.md, PROPOSALS.md).
func TestSupportedLinesReadReleaseLines(t *testing.T) {
	looper, err := os.ReadFile("fix-looper/run.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(looper), "scripts/release-lines.sh") {
		t.Error("fix-looper/run.sh: its backports do not name scripts/release-lines.sh")
	}
}
