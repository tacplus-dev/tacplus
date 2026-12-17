// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const approvedV3 = "retired:\n  release/2.0: \"retired\"\nmajors:\n  v3: \"2026-12-17, release owner: approved\"\n"

func TestReleaseBaseline(t *testing.T) {
	script, err := filepath.Abs("release-baseline.sh")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		tags   []string
		lines  string
		ref    string
		want   string
		failed bool
	}{
		{name: "patch takes the previous patch of its line", tags: []string{"v2.7.4", "v2.8.0", "v2.8.1"}, ref: "v2.8.2", want: "v2.8.1"},
		{name: "backport takes its own line, not a newer one", tags: []string{"v2.7.4", "v2.8.0", "v2.8.1"}, ref: "v2.7.5", want: "v2.7.4"},
		{name: "minor takes the newest release of an earlier line", tags: []string{"v2.7.4", "v2.8.0", "v2.8.1", "v2.7.5"}, ref: "v2.9.0", want: "v2.8.1"},
		{name: "numeric, not lexical, order", tags: []string{"v2.9.3", "v2.10.0", "v2.10.1"}, ref: "v2.10.2", want: "v2.10.1"},
		{name: "a skipped minor is not a baseline gap", tags: []string{"v2.8.1"}, ref: "v2.10.0", want: "v2.8.1"},
		{name: "an already pushed later tag is ignored", tags: []string{"v3.0.0", "v3.0.1", "v3.0.2"}, ref: "v3.0.1", want: "v3.0.0"},
		{name: "pre-releases are never a baseline", tags: []string{"v3.0.0", "v3.0.1-rc.1"}, ref: "v3.0.1", want: "v3.0.0"},
		{name: "a pre-release is checked as the release it precedes", tags: []string{"v3.0.0", "v3.0.1-rc.1"}, ref: "v3.0.1-rc.2", want: "v3.0.0"},
		{name: "a pre-release of an unapproved major fails", tags: []string{"v2.8.1"}, ref: "v3.0.0-rc.1", failed: true},
		{name: "an approved major has no baseline", tags: []string{"v2.8.1"}, lines: approvedV3, ref: "v3.0.0", want: ""},
		{name: "an unapproved major fails", tags: []string{"v2.8.1"}, lines: "retired:\n  release/2.0: \"retired\"\n", ref: "v3.0.0", failed: true},
		{name: "another major's approval does not count", tags: []string{"v3.4.1"}, lines: strings.Replace(approvedV3, "v3:", "v4:", 1), ref: "v3.0.0", failed: true},
		{name: "a major approval nested elsewhere does not count", tags: []string{"v2.8.1"}, lines: "retired:\n  v3: \"not an approval\"\n", ref: "v3.0.0", failed: true},
		{name: "no release-lines.yaml fails a major", ref: "v3.0.0", failed: true},
		{name: "shorthand fails", tags: []string{"v2.8.1"}, ref: "v2.9", failed: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRepo(t)
			files := []string{"README"}
			if c.lines != "" {
				files = append(files, "release-lines.yaml")
			}
			r.commit("init", files...)
			if c.lines != "" {
				if err := os.WriteFile(filepath.Join(r.dir, "release-lines.yaml"), []byte(c.lines), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, tg := range c.tags {
				r.tag(tg)
			}
			cmd := exec.Command("bash", script, c.ref)
			cmd.Dir = r.dir
			var stdout strings.Builder
			cmd.Stdout = &stdout
			err := cmd.Run()
			if c.failed {
				if err == nil {
					t.Fatalf("succeeded with %q, want failure", stdout.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(stdout.String()); got != c.want {
				t.Errorf("baseline = %q, want %q", got, c.want)
			}
		})
	}
}

// The release job's caller of `validate release`: run its contracts step as
// written, with go and gh stubbed, and check what it hands the CLI.
func TestReleaseWorkflowChecksContracts(t *testing.T) {
	w := readWorkflow(t, "../.github/workflows/release.yml")
	steps := w.Jobs["release"].Steps
	contracts, checksums := -1, -1
	for i, s := range steps {
		if s.ID == "contracts" {
			contracts = i
		}
		if strings.Contains(s.Run, "sha256sum") {
			checksums = i
		}
	}
	if contracts < 0 || checksums < 0 || contracts > checksums {
		t.Fatalf("contracts step %d must precede checksums step %d", contracts, checksums)
	}
	run := steps[contracts].Run
	// Nothing may let the release go on past a failed check.
	var guard struct {
		Jobs map[string]struct {
			Steps []map[string]any `yaml:"steps"`
		} `yaml:"jobs"`
	}
	data, err := os.ReadFile("../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &guard); err != nil {
		t.Fatal(err)
	}
	for i, step := range guard.Jobs["release"].Steps[contracts:] {
		for _, key := range []string{"if", "continue-on-error"} {
			if _, ok := step[key]; ok {
				t.Errorf("step %d at or after contracts sets %s", contracts+i, key)
			}
		}
	}
	// What freezes the baseline: dist/contracts.pb survives into checksums.txt
	// and the published assets.
	for _, s := range steps[contracts+1:] {
		if strings.Contains(s.Run, "rm ") && strings.Contains(s.Run, "dist") {
			t.Errorf("a later step removes dist:\n%s", s.Run)
		}
	}
	for _, want := range []string{`(cd dist && sha256sum -- * > checksums.txt`, `gh release create "$GITHUB_REF_NAME" dist/*`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("release.yml does not contain %s", want)
		}
	}
	script, err := filepath.Abs("release-baseline.sh")
	if err != nil {
		t.Fatal(err)
	}

	stubs := t.TempDir()
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/usr/bin/env bash\nset -euo pipefail\necho \""+name+" $*\" >> \"$CALLS\"\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	stub("go", `if [[ $4 == contracts ]]; then echo next > "$5"; fi
if [[ $4 == release && -n ${FAIL_RELEASE:-} ]]; then exit 1; fi
`)
	stub("gh", `if [[ -n ${FAIL_GH:-} ]]; then exit 1; fi
while (($#)); do [[ $1 == -D ]] && dir=$2; shift; done
echo prior > "$dir/contracts.pb"
echo "${CHECKSUMS_LINE:-}" > "$dir/checksums.txt"
`)

	cases := []struct {
		name     string
		tags     []string
		lines    string
		ref      string
		checksum string
		env      string
		want     []string
		failed   bool
	}{
		{
			name:     "patch is checked against the previous release's pinned contracts",
			tags:     []string{"v3.0.0"},
			ref:      "v3.0.1",
			checksum: strings.Repeat("a", 64) + "  contracts.pb",
			want: []string{
				"go run . validate contracts dist/contracts.pb",
				"gh release download v3.0.0 -R tacplus-dev/tacplus -D BASELINE -p contracts.pb -p checksums.txt",
				"go run . validate release v3.0.0 BASELINE/contracts.pb " + strings.Repeat("a", 64) + " v3.0.1 dist/contracts.pb",
			},
		},
		{
			name:  "an approved major freezes its contracts without a comparison",
			tags:  []string{"v2.8.1"},
			lines: approvedV3,
			ref:   "v3.0.0",
			want:  []string{"go run . validate contracts dist/contracts.pb"},
		},
		{
			name:   "an unapproved major stops the release",
			tags:   []string{"v2.8.1"},
			ref:    "v3.0.0",
			want:   []string{"go run . validate contracts dist/contracts.pb"},
			failed: true,
		},
		{
			name:     "a baseline release without pinned contracts stops the release",
			tags:     []string{"v3.0.0"},
			ref:      "v3.0.1",
			checksum: strings.Repeat("b", 64) + "  tacplus-3-0-0-linux-amd64",
			want: []string{
				"go run . validate contracts dist/contracts.pb",
				"gh release download v3.0.0 -R tacplus-dev/tacplus -D BASELINE -p contracts.pb -p checksums.txt",
			},
			failed: true,
		},
		{
			name:     "a failed comparison stops the release",
			tags:     []string{"v3.0.0"},
			ref:      "v3.0.1",
			checksum: strings.Repeat("a", 64) + "  contracts.pb",
			env:      "FAIL_RELEASE=1",
			want: []string{
				"go run . validate contracts dist/contracts.pb",
				"gh release download v3.0.0 -R tacplus-dev/tacplus -D BASELINE -p contracts.pb -p checksums.txt",
				"go run . validate release v3.0.0 BASELINE/contracts.pb " + strings.Repeat("a", 64) + " v3.0.1 dist/contracts.pb",
			},
			failed: true,
		},
		{
			name: "an unpublished baseline release stops the release",
			tags: []string{"v3.0.0"},
			ref:  "v3.0.1",
			env:  "FAIL_GH=1",
			want: []string{
				"go run . validate contracts dist/contracts.pb",
				"gh release download v3.0.0 -R tacplus-dev/tacplus -D BASELINE -p contracts.pb -p checksums.txt",
			},
			failed: true,
		},
		{
			name:     "a pre-release is checked as the release it precedes",
			tags:     []string{"v3.0.0"},
			ref:      "v3.1.0-rc.1",
			checksum: strings.Repeat("c", 64) + "  contracts.pb",
			want: []string{
				"go run . validate contracts dist/contracts.pb",
				"gh release download v3.0.0 -R tacplus-dev/tacplus -D BASELINE -p contracts.pb -p checksums.txt",
				"go run . validate release v3.0.0 BASELINE/contracts.pb " + strings.Repeat("c", 64) + " v3.1.0 dist/contracts.pb",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			origin := newRepo(t)
			origin.commit("init", "README")
			for _, tg := range c.tags {
				origin.tag(tg)
			}
			work := t.TempDir()
			if out, err := exec.Command("git", "clone", "-q", "--no-tags", origin.dir, work).CombinedOutput(); err != nil {
				t.Fatalf("clone: %v\n%s", err, out)
			}
			if err := os.MkdirAll(filepath.Join(work, "scripts"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(script, filepath.Join(work, "scripts", "release-baseline.sh")); err != nil {
				t.Fatal(err)
			}
			if c.lines != "" {
				if err := os.WriteFile(filepath.Join(work, "release-lines.yaml"), []byte(c.lines), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			calls := filepath.Join(t.TempDir(), "calls")
			cmd := exec.Command("bash", "-c", run)
			cmd.Dir = work
			cmd.Env = append(os.Environ(),
				"PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"),
				"CALLS="+calls,
				"CHECKSUMS_LINE="+c.checksum,
				"GITHUB_REF_NAME="+c.ref,
				"GITHUB_REPOSITORY=tacplus-dev/tacplus",
				"GH_TOKEN=unused")
			if c.env != "" {
				cmd.Env = append(cmd.Env, c.env)
			}
			out, err := cmd.CombinedOutput()
			if c.failed != (err != nil) {
				t.Fatalf("err = %v, want failure %v\n%s", err, c.failed, out)
			}
			data, _ := os.ReadFile(calls)
			got := strings.TrimSpace(string(data))
			// The baseline directory is a fresh mktemp -d: name it by its role.
			if _, after, ok := strings.Cut(got, " -D "); ok {
				dir, _, _ := strings.Cut(after, " ")
				got = strings.ReplaceAll(got, dir, "BASELINE")
			}
			if want := strings.Join(c.want, "\n"); got != want {
				t.Errorf("calls:\n%s\nwant:\n%s", got, want)
			}
			if b, err := os.ReadFile(filepath.Join(work, "dist", "contracts.pb")); err != nil || string(b) != "next\n" {
				t.Errorf("dist/contracts.pb = %q, %v", b, err)
			}
		})
	}
}
