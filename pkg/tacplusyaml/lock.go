// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"gopkg.in/yaml.v3"
)

// A repository pins, in tacplus.lock beside its tacplus.yaml, the exact tacplus
// release its builds run and the build image they run in, by digest:
//
//	tacplus: 2.6.1
//	build_image: ghcr.io/tacplus-dev/tacplus/build:2.6.1@sha256:<64 hex>
//
// A build is then fully determined by its commit
// (tacplus-dev/roadmap:decisions/deterministic-builds-2026-10-27.md): the build
// image's tacplus (images/tacplus.sh) runs exactly this version, verified
// against the release's checksums.txt, and never resolves "newest". Moving the
// pin is `tacplus pin`, in a commit; a build never moves it.
//
// The floor (tacplus: in tacplus.yaml) stays what it was: the oldest
// MAJOR.MINOR whose features the repository uses. The lock is what it runs.
//
// Until the first external release a consumer may follow main instead (#1154;
// tacplus-dev/roadmap: decisions/release-cycle-2026-12-01.md, rule 5): the
// newest green main build, by its commit and the build image main's own gates
// ran it in (tacplus's build.lock at that commit), by digest:
//
//	tacplus: main
//	commit: <40 hex>
//	build_image: ghcr.io/tacplus-dev/tacplus/build:<tag>@sha256:<64 hex>
//
// The build image's tacplus builds that commit from source, verified by git,
// and runs it; `tacplus pin` moves the pin to main's newest green build.
//
// A tacplus.lock also locks every dependency the project follows at main
// (`name@main` in depends; see CheckDepends), by its contract's commit, as
// fleet.lock records a main release:
//
//	depends:
//	  - name: kernel
//	    version: main-<12 hex>
//	    commit: <40 hex>
//
// Generation fetches exactly that commit; `tacplus pin` moves it to the
// contract repo's main head, forward only. The entries are indented, so the
// build image's tacplus (which reads the top-level keys with sed) never sees
// their commit: lines.

// LockFilename is the pin file, beside tacplus.yaml.
const LockFilename = "tacplus.lock"

// BuildLockFilename is the pin of a repository with no tacplus.yaml or
// fleet.yaml, which pins only the build image its gates run in (tacplus#340);
// a main pin there has the same three lines.
const BuildLockFilename = "build.lock"

// Lock is the tacplus.lock schema.
type Lock struct {
	Tacplus    string         `yaml:"tacplus"`
	Commit     string         `yaml:"commit,omitempty"` // a main pin's commit, 40 hex; a release's has none
	BuildImage string         `yaml:"build_image"`
	Depends    []LockedDepend `yaml:"depends,omitempty"` // the dependencies followed at main, by name
}

// LockedDepend is the contract commit a dependency followed at main
// (name@main) is generated against.
type LockedDepend struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"` // main-<12 hex> of Commit
	Commit  string `yaml:"commit"`  // the contract repo's commit, 40 hex
}

// Equal reports whether two locks pin the same.
func (l Lock) Equal(o Lock) bool {
	if l.Tacplus != o.Tacplus || l.Commit != o.Commit || l.BuildImage != o.BuildImage || len(l.Depends) != len(o.Depends) {
		return false
	}
	for i := range l.Depends {
		if l.Depends[i] != o.Depends[i] {
			return false
		}
	}
	return true
}

// DependCommit returns the commit the lock locks dependency name at, if any.
func (l Lock) DependCommit(name string) (string, bool) {
	for _, d := range l.Depends {
		if d.Name == name {
			return d.Commit, true
		}
	}
	return "", false
}

// Main is the tacplus: of a lock that follows main.
const Main = "main"

var (
	lockVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	lockCommitRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// An image reference by digest, optionally with the tag it was resolved
	// from: <name>[:<tag>]@sha256:<64 hex>. The digest is what pulls.
	lockImageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*(?::([A-Za-z0-9_][A-Za-z0-9._-]*))?@sha256:[0-9a-f]{64}$`)
)

// Validate refuses a lock that does not pin both an exact release (or a main
// commit) and an image digest.
func (l Lock) Validate() error {
	if err := l.validateDepends(); err != nil {
		return err
	}
	im := lockImageRe.FindStringSubmatch(l.BuildImage)
	if l.IsMain() {
		if !lockCommitRe.MatchString(l.Commit) {
			return fmt.Errorf("%s: commit: %q must be the main build's full commit, 40 hex, lower-case", LockFilename, l.Commit)
		}
		if im == nil {
			return fmt.Errorf("%s: build_image: %q must name the image by digest (<name>[:<tag>]@sha256:<64 hex>)", LockFilename, l.BuildImage)
		}
		// Main's build image is the one its gates ran in, of whichever tag.
		return nil
	}
	vm := lockVersionRe.FindStringSubmatch(l.Tacplus)
	if vm == nil {
		return fmt.Errorf("%s: tacplus: %q must be an exact MAJOR.MINOR.PATCH release, or main", LockFilename, l.Tacplus)
	}
	if l.Commit != "" {
		return fmt.Errorf("%s: commit: is main's (tacplus: main); a release's pin is its version", LockFilename)
	}
	if im == nil {
		return fmt.Errorf("%s: build_image: %q must name the image by digest (<name>[:<tag>]@sha256:<64 hex>)", LockFilename, l.BuildImage)
	}
	// A tag that names a version must name the pin's line: the image's tacplus
	// refuses a pin of another line.
	if tm := lockVersionRe.FindStringSubmatch(im[1]); tm != nil && (tm[1] != vm[1] || tm[2] != vm[2]) {
		return fmt.Errorf("%s: build_image %q is of line %s.%s, but tacplus %s is of line %s.%s", LockFilename, l.BuildImage, tm[1], tm[2], l.Tacplus, vm[1], vm[2])
	}
	return nil
}

// validateDepends refuses a locked dependency that is not a registry name at
// a full commit, named twice, or out of order (the lock is sorted by name, so
// relocking yields one diff).
func (l Lock) validateDepends() error {
	for i, d := range l.Depends {
		if m := dependRe.FindStringSubmatch(d.Name); m == nil || m[2] != "" {
			return fmt.Errorf("%s: depends: %q is not a registry name", LockFilename, d.Name)
		}
		if !lockCommitRe.MatchString(d.Commit) {
			return fmt.Errorf("%s: depends: %s: commit %q must be the contract's full commit, 40 hex, lower-case", LockFilename, d.Name, d.Commit)
		}
		if d.Version != MainVersion(d.Commit) {
			return fmt.Errorf("%s: depends: %s: version %q must be %s, its commit's", LockFilename, d.Name, d.Version, MainVersion(d.Commit))
		}
		if i > 0 && l.Depends[i-1].Name >= d.Name {
			return fmt.Errorf("%s: depends: %q and %q: each name once, sorted by name", LockFilename, l.Depends[i-1].Name, d.Name)
		}
	}
	return nil
}

// IsMain reports whether the lock follows main.
func (l Lock) IsMain() bool { return l.Tacplus == Main }

// Version is what the pinned tacplus reports itself as: the release, or
// main-<12 hex> for a main build. The lock must be valid.
func (l Lock) Version() string {
	if l.IsMain() {
		return MainVersion(l.Commit)
	}
	return l.Tacplus
}

// MainVersion is the version a main build of commit reports: main-<12 hex>.
func MainVersion(commit string) string {
	if len(commit) > 12 {
		commit = commit[:12]
	}
	return Main + "-" + commit
}

// Line returns the pin's MAJOR.MINOR, "" for a main pin. The lock must be valid.
func (l Lock) Line() string {
	vm := lockVersionRe.FindStringSubmatch(l.Tacplus)
	if vm == nil {
		return ""
	}
	return vm[1] + "." + vm[2]
}

// ReadLock reads and validates dir/tacplus.lock. A missing file is an error
// satisfying errors.Is(err, os.ErrNotExist).
func ReadLock(dir string) (*Lock, error) {
	return ReadLockFile(dir, LockFilename)
}

// ReadLockFile is ReadLock of dir/name (tacplus.lock or build.lock).
func ReadLockFile(dir, name string) (*Lock, error) {
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := yaml.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := l.Validate(); err != nil {
		return nil, err
	}
	return &l, nil
}

// WriteLock validates l and writes it to dir/tacplus.lock. The format is
// fixed, one `key: value` line per field, because images/tacplus.sh reads it
// with sed.
func WriteLock(dir string, l Lock) error {
	return WriteLockFile(dir, LockFilename, l)
}

// WriteLockFile is WriteLock to dir/name (tacplus.lock or build.lock).
func WriteLockFile(dir, name string, l Lock) error {
	if err := l.Validate(); err != nil {
		return err
	}
	content := "# The tacplus release and build image every build of this repository runs, exactly.\n" +
		"# Written by `tacplus pin`; move it with `tacplus pin`, in a commit. A build never moves it.\n" +
		"tacplus: " + l.Tacplus + "\n"
	if l.IsMain() {
		content += "commit: " + l.Commit + "\n"
	}
	content += "build_image: " + l.BuildImage + "\n"
	if len(l.Depends) > 0 {
		content += "# The dependencies this repository follows at main (name@main in depends), by contract commit.\n" +
			"depends:\n"
		for _, d := range l.Depends {
			content += "  - name: " + d.Name + "\n    version: " + d.Version + "\n    commit: " + d.Commit + "\n"
		}
	}
	return os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
}
