// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/oci"
	"github.com/tacplus-dev/tacplus/pkg/runner"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

const (
	// pinImageRepo is the build image's repository on the registry; the lock
	// names it as pinImageName.
	pinImageRepo = "tacplus-dev/tacplus/build"
	pinImageName = "ghcr.io/" + pinImageRepo
	// pinProbeAsset is the binary whose checksum entry shows a release's
	// binaries were published.
	pinProbeAsset = "linux-amd64"
)

// A var so tests can point it at a fake registry.
var pinRegistryBase = "https://ghcr.io"

// pinMainBranch is the branch at main's newest green build: the last commit
// of main the rolling check found green (tacplus-dev/looper#249).
const pinMainBranch = "main-green"

var (
	pinVersion string
	pinCheck   bool
)

var pinVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)(?:\.(\d+))?$`)

// GetPinCmd returns the pin cobra command.
func GetPinCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pin",
		Short: "Pin this repository's tacplus release and build image (tacplus.lock)",
		Long: `Write tacplus.lock beside tacplus.yaml: the exact tacplus release every build
of this repository runs, and the build image it runs in, by digest:

  tacplus: 2.6.1
  build_image: ghcr.io/` + pinImageRepo + `:2.6.1@sha256:...

A build runs exactly the pin and never resolves "newest": the build image's
tacplus refuses a repository without one. Moving the pin is this command, and
then a commit of tacplus.lock; a build never moves it.

Version selection:
  (default)         Newest patch of the pin's line (of the tacplus.yaml
                    floor when there is no pin yet); main's newest green
                    build when the pin (or the floor) is main
  --version 2.7     Newest patch of 2.7
  --version 2.7.0   Exactly v2.7.0
  --version main    Main's newest green build: the commit at ` + pinMainBranch + `
                    and the build image its build.lock names, by digest

The release must have published its binaries (checksums.txt) and its build
image (build:X.Y.Z). A main pin is written as

  tacplus: main
  commit: <40 hex>
  build_image: ghcr.io/` + pinImageRepo + `:<tag>@sha256:...

and the build image's tacplus builds that commit from source. A main pin
moves forward only, and the command prints the tacplus commit range it moved
across. A repository with no tacplus.yaml or fleet.yaml that pins its build
image in build.lock is pinned there. GITHUB_TOKEN is used for GitHub when set.

A project that follows a dependency at main (name@main in tacplus.yaml
depends) has its contract commit locked here too, beside the release:

  depends:
    - name: kernel
      version: main-<12 hex>
      commit: <40 hex>

This command moves each to the contract repo's main head, forward only, and
prints the range it moved across. It resolves them through the registry as a
build does (GH_TOKEN for a private registry or contract on GitHub).

--check changes nothing: it prints what pinning would move and fails when
the lock is not what pinning would write.`,
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			return pin(cwd, pinVersion, pinCheck)
		},
	}
	cmd.Flags().StringVarP(&pinVersion, "version", "v", "", "version to pin: MAJOR.MINOR (its newest patch) or MAJOR.MINOR.PATCH")
	cmd.Flags().BoolVar(&pinCheck, "check", false, "write nothing; fail when pinning would change the lock (a newer release or main build, or a dependency's main moved)")
	return cmd
}

// pin resolves the release and build image to pin, and the dependencies
// followed at main, and writes dir/tacplus.lock (dir/build.lock in a
// repository that pins only its build image). With check it writes nothing
// and fails when the lock is not what it would write.
func pin(dir, version string, check bool) error {
	floor, lockName, err := projectFloor(dir)
	if err != nil {
		return err
	}
	old, err := tacplusyaml.ReadLockFile(dir, lockName)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil && lockName == tacplusyaml.BuildLockFilename:
		// A build.lock pinning its build image alone: no tacplus pin yet.
		old = nil
	case err != nil:
		return err
	}
	w := pinWriter{dir: dir, lockName: lockName, old: old, check: check}
	if lockName == tacplusyaml.LockFilename {
		var was []tacplusyaml.LockedDepend
		if old != nil {
			was = old.Depends
		}
		if w.depends, w.moves, err = runner.RelockMainDepends(dir, was); err != nil {
			return err
		}
	}

	want := version
	switch {
	case want != "":
	case old != nil && old.IsMain(), floor == tacplusyaml.Main:
		want = tacplusyaml.Main
	case old != nil:
		want = old.Line()
	case floor != "":
		want = floor
	default:
		return fmt.Errorf("no pin and no floor (tacplus: in %s) to take the line from: run tacplus pin --version MAJOR.MINOR (or main)", tacplusyaml.Filename)
	}
	token := os.Getenv("GITHUB_TOKEN")
	if want == tacplusyaml.Main {
		return pinMain(w, floor, token)
	}
	if floor == tacplusyaml.Main {
		return fmt.Errorf("%s: this project follows tacplus main (tacplus: main), so it pins main, not %s: run tacplus pin --version main", tacplusyaml.Filename, want)
	}
	vm := pinVersionRe.FindStringSubmatch(strings.TrimPrefix(want, "v"))
	if vm == nil {
		return fmt.Errorf("invalid version %q: use MAJOR.MINOR, MAJOR.MINOR.PATCH or main", want)
	}

	releases, err := fetchReleases(token)
	if err != nil {
		return fmt.Errorf("fetching releases: %w", err)
	}
	var tag string
	if vm[3] != "" {
		tag = "v" + strings.TrimPrefix(want, "v")
		if !contains(releases, tag) {
			return fmt.Errorf("no release %s", tag)
		}
	} else if tag, err = highestPatchFor(releases, vm[1]+"."+vm[2]); err != nil {
		return err
	}
	resolved := strings.TrimPrefix(tag, "v")
	if err := tacplusyaml.CheckFloor(floor, resolved); err != nil {
		return err
	}

	// The release's binaries, which the build image's tacplus downloads and
	// checks against this file.
	parts := strings.Split(resolved, ".")
	if _, err := fetchChecksum(token, tag, fmt.Sprintf("tacplus-%s-%s-%s-%s", parts[0], parts[1], parts[2], pinProbeAsset)); err != nil {
		return fmt.Errorf("release %s has no published binaries (%s): %w", tag, checksumsAsset, err)
	}
	digest, err := buildImageDigest(resolved)
	if err != nil {
		return err
	}

	lock := tacplusyaml.Lock{Tacplus: resolved, BuildImage: pinImageName + ":" + resolved + "@" + digest}
	return w.write(lock, "")
}

// pinWriter writes a pin: the lock it replaces (old, nil when none), the
// dependencies followed at main that the new one locks and what of them moved,
// and whether only to check.
type pinWriter struct {
	dir, lockName string
	old           *tacplusyaml.Lock
	depends       []tacplusyaml.LockedDepend
	moves         []string
	check         bool
}

// write writes lock, with the dependencies followed at main, to
// dir/lockName and says what moved: from old, and across which tacplus
// commits (rng, a compare URL) when it is known. With check it writes nothing
// and fails when the lock on disk differs.
func (w pinWriter) write(lock tacplusyaml.Lock, rng string) error {
	dir, lockName, old := w.dir, w.lockName, w.old
	lock.Depends = w.depends
	if err := lock.Validate(); err != nil {
		return err
	}
	for _, m := range w.moves {
		fmt.Printf("depends %s\n", m)
	}
	if w.check {
		if old != nil && old.Equal(lock) {
			fmt.Printf("%s is current: tacplus %s (%s)\n", lockName, lock.Version(), lock.BuildImage)
			return nil
		}
		fmt.Printf("tacplus pin would pin tacplus %s, build image %s.\n", lock.Version(), lock.BuildImage)
		if rng != "" {
			fmt.Printf("tacplus changes: %s\n", rng)
		}
		return fmt.Errorf("%s is not what tacplus pin writes now: run tacplus pin and commit %s", lockName, lockName)
	}
	if err := tacplusyaml.WriteLockFile(dir, lockName, lock); err != nil {
		return err
	}
	if old != nil && old.Equal(lock) {
		fmt.Printf("%s already pins tacplus %s (%s)\n", lockName, lock.Version(), lock.BuildImage)
		return nil
	}
	from := ""
	if old != nil {
		from = " (was " + old.Version() + ")"
		if old.Tacplus == lock.Tacplus && old.Commit == lock.Commit && old.BuildImage == lock.BuildImage {
			from = " (unchanged; its dependencies followed at main moved)"
		}
	}
	fmt.Printf("Pinned tacplus %s%s, build image %s.\n", lock.Version(), from, lock.BuildImage)
	if rng != "" {
		fmt.Printf("tacplus changes: %s\n", rng)
	}
	fmt.Printf("Commit %s.\n", lockName)
	return nil
}

// pinMain pins main's newest green build (#1154; tacplus-dev/roadmap:
// decisions/release-cycle-2026-12-01.md, rule 5): main-green's commit, and the
// build image main's own gates ran it in, tacplus's build.lock at that commit,
// by digest. A main pin moves forward only.
func pinMain(w pinWriter, floor, token string) error {
	lockName, old := w.lockName, w.old
	commit, err := mainGreenCommit(token)
	if err != nil {
		return err
	}
	if err := tacplusyaml.CheckFloor(floor, tacplusyaml.MainVersion(commit)); err != nil {
		return err
	}
	from := ""
	switch {
	case old != nil && old.IsMain():
		from = old.Commit
	case old != nil:
		from = "v" + old.Tacplus
	}
	if old != nil && old.IsMain() && old.Commit != commit {
		status, err := compareStatus(token, old.Commit, commit)
		if err != nil {
			return fmt.Errorf("comparing the pinned main build %s with %s's %s: %w", old.Commit, pinMainBranch, commit, err)
		}
		if status == "behind" {
			fmt.Printf("%s pins tacplus %s, past %s's %s: left as it is (a main pin moves forward only).\n", lockName, old.Version(), pinMainBranch, tacplusyaml.MainVersion(commit))
			// The dependencies followed at main still move.
			return w.write(*old, "")
		}
	}
	img, err := mainBuildImage(token, commit)
	if err != nil {
		return err
	}
	rng := ""
	if from != "" && from != commit {
		rng = fmt.Sprintf("%s/%s/compare/%s...%s", upgradeDownloadBase, upgradeRepo, from, commit)
	}
	return w.write(tacplusyaml.Lock{Tacplus: tacplusyaml.Main, Commit: commit, BuildImage: img}, rng)
}

// mainGreenCommit returns the commit at main-green: main's newest green build.
func mainGreenCommit(token string) (string, error) {
	var c struct {
		SHA string `json:"sha"`
	}
	if err := getJSON(fmt.Sprintf("%s/repos/%s/commits/%s", upgradeAPIBase, upgradeRepo, pinMainBranch), token, &c); err != nil {
		return "", fmt.Errorf("reading %s's newest green main build (%s): %w", upgradeRepo, pinMainBranch, err)
	}
	if !mainCommitRe.MatchString(c.SHA) {
		return "", fmt.Errorf("%s of %s is %q, not a commit", pinMainBranch, upgradeRepo, c.SHA)
	}
	return c.SHA, nil
}

var mainCommitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// mainBuildImage returns the build image tacplus's own gates run in at commit:
// the build_image of its build.lock there, which must be tacplus's build image
// by digest.
func mainBuildImage(token, commit string) (string, error) {
	where := fmt.Sprintf("%s's %s at %s", upgradeRepo, tacplusyaml.BuildLockFilename, commit)
	resp, err := httpGetAccept(fmt.Sprintf("%s/repos/%s/contents/%s?ref=%s", upgradeAPIBase, upgradeRepo, tacplusyaml.BuildLockFilename, commit), token, "application/vnd.github.raw")
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", where, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("reading %s: HTTP %d: %s", where, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var lock struct {
		BuildImage string `yaml:"build_image"`
	}
	if err := yaml.Unmarshal(body, &lock); err != nil {
		return "", fmt.Errorf("%s: %w", where, err)
	}
	if !mainImageRe.MatchString(lock.BuildImage) {
		return "", fmt.Errorf("%s: build_image %q is not %s by digest", where, lock.BuildImage, pinImageName)
	}
	return lock.BuildImage, nil
}

var mainImageRe = regexp.MustCompile(`^` + regexp.QuoteMeta(pinImageName) + `(:[A-Za-z0-9_][A-Za-z0-9._-]*)?@sha256:[0-9a-f]{64}$`)

// compareStatus returns GitHub's status of head against base: ahead, behind,
// diverged or identical.
func compareStatus(token, base, head string) (string, error) {
	var c struct {
		Status string `json:"status"`
	}
	if err := getJSON(fmt.Sprintf("%s/repos/%s/compare/%s...%s", upgradeAPIBase, upgradeRepo, base, head), token, &c); err != nil {
		return "", err
	}
	return c.Status, nil
}

// getJSON decodes a GitHub API answer into v.
func getJSON(url, token string, v any) error {
	resp, err := httpGet(url, token)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// projectFloor returns the tacplus: floor of dir's tacplus.yaml (or
// fleet.yaml), "" when it declares none, and the pin file beside it:
// tacplus.lock, or build.lock in a repository with neither that pins its build
// image there. Only the one key is read: the full config's own floor check is
// against the running binary, and pin may move a repository to another line
// than its own.
func projectFloor(dir string) (string, string, error) {
	for _, name := range []string{tacplusyaml.Filename, "fleet.yaml"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		var cfg struct {
			Tacplus string `yaml:"tacplus"`
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return "", "", fmt.Errorf("%s: %w", name, err)
		}
		return cfg.Tacplus, tacplusyaml.LockFilename, nil
	}
	if _, err := os.Stat(filepath.Join(dir, tacplusyaml.BuildLockFilename)); err == nil {
		return "", tacplusyaml.BuildLockFilename, nil
	}
	return "", "", fmt.Errorf("no %s (or fleet.yaml, or %s) in %s: tacplus pin writes %s beside it", tacplusyaml.Filename, tacplusyaml.BuildLockFilename, dir, tacplusyaml.LockFilename)
}

// highestPatchFor returns the release tag with the highest patch on the
// MAJOR.MINOR line, by number: the API orders by date, and a line's backport
// can be cut after a newer line's release. Pre-releases are not candidates.
func highestPatchFor(releases []string, majorMinor string) (string, error) {
	best, bestPatch := "", -1
	prefix := "v" + majorMinor + "."
	for _, tag := range releases {
		if !strings.HasPrefix(tag, prefix) {
			continue
		}
		p, err := strconv.Atoi(strings.TrimPrefix(tag, prefix))
		if err != nil {
			continue
		}
		if p > bestPatch {
			best, bestPatch = tag, p
		}
	}
	if best == "" {
		return "", fmt.Errorf("no release found matching %s.x", majorMinor)
	}
	return best, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// buildImageDigest returns the digest of build:<version> on the registry,
// asking anonymously as a public pull does.
func buildImageDigest(version string) (string, error) {
	ref := pinImageName + ":" + version
	digest, err := oci.Digest(upgradeHTTPClient, pinRegistryBase, pinImageRepo, version, "")
	if errors.Is(err, oci.ErrNotPublished) {
		return "", fmt.Errorf("%s is not published (yet): the release's build image is pushed by .github/workflows/images.yml from its tag", ref)
	}
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", ref, err)
	}
	return digest, nil
}
