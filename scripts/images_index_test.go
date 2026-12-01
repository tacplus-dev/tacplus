// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// checkIndex runs images-check-index.sh against a fake docker whose
// `buildx imagetools inspect <ref> --format '{{json .Image}}'` prints image,
// in the Actions run 46548595204, attempt 1, started at runStart.
func checkIndex(t *testing.T, image string) (string, error) {
	t.Helper()
	script, err := filepath.Abs("images-check-index.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "image.json"), []byte(image), 0o644); err != nil {
		t.Fatal(err)
	}
	fake := "#!/usr/bin/env bash\n" +
		`[[ "$*" == "buildx imagetools inspect ghcr.io/x/build:20261108-abc1234 --format {{json .Image}}" ]] || { echo "unexpected: docker $*" >&2; exit 2; }` + "\n" +
		`exec cat "` + filepath.Join(dir, "image.json") + `"` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	// images.yml passes the run's start, which the check no longer reads.
	cmd := exec.Command("bash", script, "ghcr.io/x/build:20261108-abc1234", runStart)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "GITHUB_RUN_ID=46548595204", "GITHUB_RUN_ATTEMPT=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// This run's APT_REFRESH (its run id and attempt), and its start,
// 2026-12-01T00:51:24Z.
const (
	runRefresh = "46548595204-1"
	runStart   = "1796086284"
)

func TestImagesCheckIndex(t *testing.T) {
	// An image's config: created is the commit's time when the build is
	// reproducible (SOURCE_DATE_EPOCH, images/image-build.sh), so only the
	// label says which run built it.
	cfg := func(created, refresh string) string {
		labels := `{"org.opencontainers.image.title":"tacplus build"}`
		if refresh != "" {
			labels = `{"org.opencontainers.image.title":"tacplus build","dev.tacplus.apt-refresh":"` + refresh + `"}`
		}
		return `{"created":"` + created + `","architecture":"x","config":{"Labels":` + labels + `}}`
	}
	for _, tc := range []struct {
		name, image string
		refused     string // empty: accepted
	}{
		{"both platforms built by this run",
			`{"linux/amd64":` + cfg("2026-11-08T00:15:35.123456789Z", runRefresh) + `,"linux/arm64":` + cfg("2026-11-08T00:43:15Z", runRefresh) + `}`, ""},
		// #830: v2.7.1's run built both platforms with SOURCE_DATE_EPOCH, so
		// each was created at the commit, 47 minutes before the run started.
		{"both built by this run, created at the commit before the run started",
			`{"linux/amd64":` + cfg("2026-12-01T00:04:46Z", runRefresh) + `,"linux/arm64":` + cfg("2026-12-01T00:04:46Z", runRefresh) + `}`, ""},
		// #369: v2.6.2's arm64 leg was all registry-cache hits and re-pushed
		// v2.6.1's image, built by another run.
		{"arm64 is an older run's image",
			`{"linux/amd64":` + cfg("2026-11-08T00:15:35Z", runRefresh) + `,"linux/arm64":` + cfg("2026-11-05T20:28:07Z", "46000000000-1") + `}`,
			"linux/arm64 was built by run 46000000000-1, not this run (46548595204-1)"},
		{"amd64 without the label (built before it existed)",
			`{"linux/amd64":` + cfg("2026-11-08T00:15:35Z", "") + `,"linux/arm64":` + cfg("2026-11-08T00:43:15Z", runRefresh) + `}`,
			"linux/amd64 was built by run (none), not this run (46548595204-1)"},
		{"arm64 missing",
			`{"linux/amd64":` + cfg("2026-11-08T00:15:35Z", runRefresh) + `}`, "has no linux/arm64 image"},
		{"amd64 missing",
			`{"linux/arm64":` + cfg("2026-11-08T00:15:35Z", runRefresh) + `}`, "has no linux/amd64 image"},
		{"a single-platform image, not an index",
			cfg("2026-11-08T00:15:35Z", runRefresh), "has no linux/amd64 image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkIndex(t, tc.image)
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("refused: %v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("accepted; want refused with %q\n%s", tc.refused, out)
			}
			if !strings.Contains(out, tc.refused) {
				t.Fatalf("refused with\n%s\nwant %q", out, tc.refused)
			}
		})
	}
}

// The OS upgrade in each image is a layer the registry cache would otherwise
// hand back unchanged as long as the image it starts from has not moved (#369):
// it must depend on APT_REFRESH, and images.yml must pass a value unique to
// the run, so every run rebuilds it with the current Debian packages.
func TestImagesAptUpgradeRebuildsEachRun(t *testing.T) {
	for _, f := range []string{"../images/base.Dockerfile", "../images/build.Dockerfile"} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := strings.ReplaceAll(string(data), "\\\n", " ")
		lines := strings.Split(src, "\n")
		var stage bool // APT_REFRESH declared in the current stage
		var upgrades, labels int
		for _, l := range lines {
			switch {
			case strings.HasPrefix(l, "FROM "):
				stage = false
			case l == "ARG APT_REFRESH" || strings.HasPrefix(l, "ARG APT_REFRESH="):
				stage = true
			// The final image names the run that built it (#830):
			// images-check-index.sh reads it.
			case strings.HasPrefix(l, "LABEL ") && strings.Contains(l, `dev.tacplus.apt-refresh="${APT_REFRESH}"`):
				labels++
				if !stage {
					t.Errorf("%s: the dev.tacplus.apt-refresh label before ARG APT_REFRESH:\n%s", f, l)
				}
			case strings.HasPrefix(l, "RUN ") && strings.Contains(l, "apt-get upgrade"):
				upgrades++
				if !stage || !strings.Contains(l, "${APT_REFRESH}") {
					t.Errorf("%s: an apt-get upgrade that does not depend on APT_REFRESH:\n%s", f, l)
				}
			}
		}
		if upgrades == 0 {
			t.Errorf("%s: no apt-get upgrade", f)
		}
		if labels != 1 {
			t.Errorf("%s: %d LABEL dev.tacplus.apt-refresh=\"${APT_REFRESH}\", want 1", f, labels)
		}
	}
	wf, err := os.ReadFile("../.github/workflows/images.yml")
	if err != nil {
		t.Fatal(err)
	}
	// Every build of base or build: each image is built either in the build
	// image (tacplus-image-build, #315) or with buildx on the runner, and each
	// path names its Dockerfile once.
	builds := len(regexp.MustCompile(`images/(base|build)\.Dockerfile`).FindAll(wf, -1))
	if builds < 2 {
		t.Errorf("images.yml builds %d of base and build, want at least 2", builds)
	}
	pass := regexp.MustCompile(`APT_REFRESH=\$\{\{ github\.run_id \}\}-\$\{\{ github\.run_attempt \}\}`)
	if n := len(pass.FindAll(wf, -1)); n != builds {
		t.Errorf("images.yml passes APT_REFRESH=<run id>-<attempt> to %d builds, want %d (every build of base and build)", n, builds)
	}
	check := regexp.MustCompile(`scripts/images-check-index\.sh"? "\$NS/(base|build):`)
	if n := len(check.FindAll(wf, -1)); n != 2 {
		t.Errorf("images.yml checks %d pushed indexes with images-check-index.sh, want 2 (base and build)", n)
	}
}
