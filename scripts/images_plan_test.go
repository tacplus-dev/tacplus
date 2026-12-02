// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo is a throwaway git history built one commit at a time.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	r := &repo{t: t, dir: t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r *repo) git(args ...string) {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// commit writes each file (contents: the message) and commits them.
func (r *repo) commit(msg string, files ...string) {
	r.t.Helper()
	for _, f := range files {
		p := filepath.Join(r.dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(msg), 0o644); err != nil {
			r.t.Fatal(err)
		}
		r.git("add", f)
	}
	r.git("commit", "-q", "--allow-empty", "-m", msg)
}

func (r *repo) tag(name string) {
	r.git("tag", name)
}

// rev resolves a revision of the fixture history to its commit hash.
func (r *repo) rev(name string) string {
	r.t.Helper()
	cmd := exec.Command("git", "rev-parse", name)
	cmd.Dir = r.dir
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("git rev-parse %s: %v", name, err)
	}
	return strings.TrimSpace(string(out))
}

// plan runs images-plan.sh in the fixture repo and returns its "<base> <build>" output.
func plan(t *testing.T, dir, event, refType, refName, rebuild, before string) string {
	t.Helper()
	script, err := filepath.Abs("images-plan.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, event, refType, rebuild, refName)
	cmd.Dir = dir
	// The event payload Actions hands the step; a push's carries before.
	payload := filepath.Join(t.TempDir(), "event.json")
	body := "{}"
	if before != "" {
		body = `{"before": "` + before + `"}`
	}
	if err := os.WriteFile(payload, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "GITHUB_EVENT_PATH="+payload)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("images-plan.sh %s %s %s: %v\n%s", event, refType, rebuild, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestImagesPlan(t *testing.T) {
	cases := []struct {
		name    string
		history func(r *repo) // builds the history; the last commit is what the run is for
		event   string
		ref     string
		refName string // the branch or tag name; main when empty
		rebuild string
		// before is the push's previous head (the event's before): a revision
		// of the fixture history, or a literal hash when it starts with "=".
		before string
		want   string
	}{
		{
			name: "main push, build.Dockerfile changed in the pushed commit",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit build", "images/build.Dockerfile")
			},
			event: "push", ref: "branch", want: "false true",
		},
		{
			name: "main push, base.Dockerfile changed in the pushed commit",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit base", "images/base.Dockerfile")
			},
			event: "push", ref: "branch", want: "true true",
		},
		{
			// Each image installs its declared list and checks its packages
			// against it (#554): a change to either is a change to the image.
			name: "main push, build.packages changed in the pushed commit",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit build list", "images/build.packages")
			},
			event: "push", ref: "branch", want: "false true",
		},
		{
			name: "main push, base.packages changed in the pushed commit",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit base list", "images/base.packages")
			},
			event: "push", ref: "branch", want: "true true",
		},
		{
			name: "main push, the packages check changed in the pushed commit",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit check", "images/packages-check.sh")
			},
			event: "push", ref: "branch", want: "true true",
		},
		{
			name: "main push, nothing under images/ changed",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("docs", "README")
			},
			event: "push", ref: "branch", want: "false false",
		},
		{
			// The bug in #901: the merge train fast-forwards main by a batch of
			// commits in one push, and the build.Dockerfile change was not the
			// last of them. The push's previous head shows it; HEAD~1 does not.
			name: "main push of several commits, build.Dockerfile changed before the last",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit build", "images/build.Dockerfile")
				r.commit("proposals", "PROPOSALS.md")
			},
			event: "push", ref: "branch", before: "HEAD~2", want: "false true",
		},
		{
			name: "main push of several commits, base.Dockerfile changed before the last",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit base", "images/base.Dockerfile")
				r.commit("state", "STATE.md")
				r.commit("proposals", "PROPOSALS.md")
			},
			event: "push", ref: "branch", before: "HEAD~3", want: "true true",
		},
		{
			name: "main push of several commits, none under images/",
			history: func(r *repo) {
				r.commit("init", "images/build.Dockerfile")
				r.commit("state", "STATE.md")
				r.commit("proposals", "PROPOSALS.md")
			},
			event: "push", ref: "branch", before: "HEAD~2", want: "false false",
		},
		{
			// A push that creates the branch has no previous head (all zeros):
			// the parent commit is all there is to diff against.
			name: "main push with no previous head",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit build", "images/build.Dockerfile")
			},
			event: "push", ref: "branch", before: "=0000000000000000000000000000000000000000", want: "false true",
		},
		{
			// A previous head the clone does not hold (a force push dropped it)
			// falls back to the parent commit too.
			name: "main push whose previous head is not in the history",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("edit build", "images/build.Dockerfile")
			},
			event: "push", ref: "branch", before: "=1111111111111111111111111111111111111111", want: "false true",
		},
		{
			// The bug in #22: a backport changed build.Dockerfile on the release
			// line, and the tag was cut on a later commit. Only the previous
			// release tag can show the change.
			name: "tag, build.Dockerfile changed by a commit before the tag's own",
			history: func(r *repo) {
				r.commit("init", "README")
				r.tag("v2.0.0")
				r.commit("backport", "images/build.Dockerfile")
				r.commit("release notes", "README")
				r.tag("v2.0.1")
			},
			event: "push", ref: "tag", want: "false true",
		},
		{
			name: "tag, base.Dockerfile changed by a commit before the tag's own",
			history: func(r *repo) {
				r.commit("init", "README")
				r.tag("v2.0.0")
				r.commit("backport", "images/base.Dockerfile")
				r.commit("release notes", "README")
				r.tag("v2.0.1")
			},
			event: "push", ref: "tag", want: "true true",
		},
		{
			// build:X.Y is rebuilt on every patch of its line (#193): each
			// release publishes its own build:X.Y.Z, carrying that line's tacplus
			// launcher, even when no image definition changed.
			name: "tag, image change already shipped in the previous tag",
			history: func(r *repo) {
				r.commit("init", "images/build.Dockerfile")
				r.tag("v2.0.0")
				r.commit("release notes", "README")
				r.tag("v2.0.1")
			},
			event: "push", ref: "tag", want: "false true",
		},
		{
			// No earlier release on this line to diff against: rebuild everything.
			name: "first tag, nothing to diff against",
			history: func(r *repo) {
				r.commit("init", "README")
				r.commit("build", "images/build.Dockerfile")
				r.tag("v2.0.0")
			},
			event: "push", ref: "tag", want: "true true",
		},
		{
			name: "schedule rebuilds base and build",
			history: func(r *repo) {
				r.commit("init", "README")
			},
			event: "schedule", ref: "branch", want: "true true",
		},
		{
			name: "manual run, rebuild=build",
			history: func(r *repo) {
				r.commit("init", "README")
			},
			event: "workflow_dispatch", ref: "branch", rebuild: "build", want: "false true",
		},
		{
			name: "manual run, rebuild=base",
			history: func(r *repo) {
				r.commit("init", "README")
			},
			event: "workflow_dispatch", ref: "branch", rebuild: "base", want: "true true",
		},
		{
			// A line rebuild (#283) always rebuilds base, so the line's images take
			// every OS security fix (apt-get upgrade), whatever rebuild says.
			name: "line rebuild on a release branch rebuilds base and build",
			history: func(r *repo) {
				r.commit("init", "README")
			},
			event: "workflow_dispatch", ref: "branch", refName: "release/2.3", rebuild: "build", want: "true true",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRepo(t)
			c.history(r)
			refName := c.refName
			if refName == "" {
				refName = "main"
			}
			before := c.before
			if strings.HasPrefix(before, "=") {
				before = before[1:]
			} else if before != "" {
				before = r.rev(before)
			}
			if got := plan(t, r.dir, c.event, c.ref, refName, c.rebuild, before); got != c.want {
				t.Errorf("plan = %q, want %q", got, c.want)
			}
		})
	}
}

// TestImagesPlanCopiedFiles: a main push changing any file of this checkout
// the build image COPYs in (images/tacplus.sh, its launcher, among them)
// rebuilds build, so main's build image carries main's launcher (#1154: the
// launcher that runs a main pin); base.Dockerfile's rebuild base and build.
func TestImagesPlanCopiedFiles(t *testing.T) {
	copies := func(dockerfile string) []string {
		data, err := os.ReadFile(filepath.Join("..", "images", dockerfile))
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) >= 3 && f[0] == "COPY" && strings.HasPrefix(f[1], "images/") {
				out = append(out, f[1])
			}
		}
		if len(out) == 0 {
			t.Fatalf("%s COPYs nothing from images/", dockerfile)
		}
		return out
	}
	for dockerfile, want := range map[string]string{"build.Dockerfile": "true", "base.Dockerfile": "true true"} {
		for _, f := range copies(dockerfile) {
			r := newRepo(t)
			r.commit("init", "README")
			r.commit("edit", f)
			got := plan(t, r.dir, "push", "branch", "main", "", "")
			if dockerfile == "build.Dockerfile" {
				got = strings.Fields(got)[1]
			}
			if got != want {
				t.Errorf("main push changing %s (COPYed by %s): plan = %q, want %q", f, dockerfile, got, want)
			}
		}
	}
}
