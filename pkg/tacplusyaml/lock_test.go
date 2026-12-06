// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
)

func TestLockValidate(t *testing.T) {
	image := "ghcr.io/tacplus-dev/tacplus/build:2.6.1@" + testDigest
	cases := []struct {
		name    string
		lock    Lock
		wantErr string // substring; "" = valid
	}{
		{"exact version and digest", Lock{Tacplus: "2.6.1", BuildImage: image}, ""},
		{"digest without a tag", Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build@" + testDigest}, ""},
		{"line, not a version", Lock{Tacplus: "2.6", BuildImage: image}, "exact MAJOR.MINOR.PATCH"},
		{"v prefix", Lock{Tacplus: "v2.6.1", BuildImage: image}, "exact MAJOR.MINOR.PATCH"},
		{"pre-release", Lock{Tacplus: "2.6.1-rc.1", BuildImage: image}, "exact MAJOR.MINOR.PATCH"},
		{"missing version", Lock{BuildImage: image}, "exact MAJOR.MINOR.PATCH"},
		{"tag, no digest", Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.6"}, "by digest"},
		{"missing image", Lock{Tacplus: "2.6.1"}, "by digest"},
		{"short digest", Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build@sha256:0123"}, "by digest"},
		{"image of another line", Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.5.0@" + testDigest}, "line 2.5"},
		{"a release with a commit", Lock{Tacplus: "2.6.1", Commit: testCommit, BuildImage: image}, "commit: is main's"},
		// A main build (#1154): its commit, and the build image main's gates ran in, of any tag.
		{"main", Lock{Tacplus: "main", Commit: testCommit, BuildImage: "ghcr.io/tacplus-dev/tacplus/build:20261128-336b3fa@" + testDigest}, ""},
		{"main, image of a release", Lock{Tacplus: "main", Commit: testCommit, BuildImage: image}, ""},
		{"main without a commit", Lock{Tacplus: "main", BuildImage: image}, "40 hex"},
		{"main, short commit", Lock{Tacplus: "main", Commit: testCommit[:12], BuildImage: image}, "40 hex"},
		{"main, upper-case commit", Lock{Tacplus: "main", Commit: strings.ToUpper(testCommit), BuildImage: image}, "40 hex"},
		{"main, image by tag", Lock{Tacplus: "main", Commit: testCommit, BuildImage: "ghcr.io/tacplus-dev/tacplus/build:latest"}, "by digest"},
		{"a branch other than main", Lock{Tacplus: "release/2.6", Commit: testCommit, BuildImage: image}, "exact MAJOR.MINOR.PATCH"},
	}
	for _, c := range cases {
		err := c.lock.Validate()
		switch {
		case c.wantErr == "" && err != nil:
			t.Errorf("%s: Validate() = %v, want valid", c.name, err)
		case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
			t.Errorf("%s: Validate() = %v, want error containing %q", c.name, err, c.wantErr)
		}
	}
}

func TestLockRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.6.1@" + testDigest}
	if err := WriteLock(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(want) {
		t.Fatalf("ReadLock = %+v, want %+v", *got, want)
	}
	// images/tacplus.sh reads the file with sed, not a YAML parser: each key
	// must be a plain `key: value` line of its own.
	data, err := os.ReadFile(filepath.Join(dir, LockFilename))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"tacplus: 2.6.1", "build_image: " + want.BuildImage} {
		if !strings.Contains("\n"+string(data), "\n"+line+"\n") {
			t.Errorf("%s has no line %q:\n%s", LockFilename, line, data)
		}
	}
}

// A main pin (#1154) round-trips too, its commit on a line of its own between
// the two, and says what it is.
func TestLockRoundTripMain(t *testing.T) {
	dir := t.TempDir()
	want := Lock{Tacplus: "main", Commit: testCommit, BuildImage: "ghcr.io/tacplus-dev/tacplus/build:20261128-336b3fa@" + testDigest}
	if err := WriteLock(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Equal(want) {
		t.Fatalf("ReadLock = %+v, want %+v", *got, want)
	}
	if !got.IsMain() || got.Line() != "" || got.Version() != "main-0123456789ab" {
		t.Fatalf("IsMain() = %v, Line() = %q, Version() = %q; want true, \"\", main-0123456789ab", got.IsMain(), got.Line(), got.Version())
	}
	data, err := os.ReadFile(filepath.Join(dir, LockFilename))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\ntacplus: main\ncommit: "+testCommit+"\nbuild_image: "+want.BuildImage+"\n") {
		t.Errorf("%s is not tacplus, commit and build_image lines:\n%s", LockFilename, data)
	}
	release := Lock{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.6.1@" + testDigest}
	if release.IsMain() || release.Line() != "2.6" || release.Version() != "2.6.1" {
		t.Fatalf("a release lock: IsMain() = %v, Line() = %q, Version() = %q", release.IsMain(), release.Line(), release.Version())
	}
}

func TestReadLockMissing(t *testing.T) {
	_, err := ReadLock(t.TempDir())
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadLock of a directory with no lock = %v, want os.ErrNotExist", err)
	}
}

func TestReadLockRefusesInvalid(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, LockFilename), []byte("tacplus: \"2.6\"\nbuild_image: ghcr.io/tacplus-dev/tacplus/build:2.6\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLock(dir); err == nil || !strings.Contains(err.Error(), "exact MAJOR.MINOR.PATCH") {
		t.Fatalf("ReadLock of a line pin = %v, want refusal", err)
	}
}

func TestWriteLockRefusesInvalid(t *testing.T) {
	dir := t.TempDir()
	if err := WriteLock(dir, Lock{Tacplus: "2.6", BuildImage: "x"}); err == nil {
		t.Fatal("WriteLock of an invalid lock succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, LockFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an invalid lock was written: %v", err)
	}
}

const testCommit2 = "89abcdef0123456789abcdef0123456789abcdef"

// The dependencies followed at main (name@main) are locked by contract
// commit, each name once, sorted, version the commit's main-<12 hex>.
func TestLockValidateDepends(t *testing.T) {
	image := "ghcr.io/tacplus-dev/tacplus/build:2.6.1@" + testDigest
	kernel := LockedDepend{Name: "kernel", Version: MainVersion(testCommit), Commit: testCommit}
	eventbus := LockedDepend{Name: "eventbus", Version: MainVersion(testCommit2), Commit: testCommit2}
	cases := []struct {
		name    string
		depends []LockedDepend
		wantErr string
	}{
		{"one", []LockedDepend{kernel}, ""},
		{"sorted", []LockedDepend{eventbus, kernel}, ""},
		{"unsorted", []LockedDepend{kernel, eventbus}, "sorted by name"},
		{"twice", []LockedDepend{kernel, kernel}, "each name once"},
		{"short commit", []LockedDepend{{Name: "kernel", Version: MainVersion(testCommit), Commit: testCommit[:12]}}, "40 hex"},
		{"version of another commit", []LockedDepend{{Name: "kernel", Version: MainVersion(testCommit2), Commit: testCommit}}, "must be main-0123456789ab"},
		{"a line, not a name", []LockedDepend{{Name: "kernel@0.2", Version: MainVersion(testCommit), Commit: testCommit}}, "not a registry name"},
	}
	for _, c := range cases {
		for _, l := range []Lock{{Tacplus: "2.6.1", BuildImage: image, Depends: c.depends}, {Tacplus: "main", Commit: testCommit, BuildImage: image, Depends: c.depends}} {
			err := l.Validate()
			switch {
			case c.wantErr == "" && err != nil:
				t.Errorf("%s (%s): Validate() = %v, want valid", c.name, l.Tacplus, err)
			case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
				t.Errorf("%s (%s): Validate() = %v, want error containing %q", c.name, l.Tacplus, err, c.wantErr)
			}
		}
	}
}

// Locked dependencies round-trip, after the top-level keys and indented, so
// the build image's tacplus, which reads tacplus.lock with sed (lock_get in
// images/tacplus.sh), still reads the pin's own tacplus, commit and image.
func TestLockRoundTripDepends(t *testing.T) {
	for _, want := range []Lock{
		{Tacplus: "2.6.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.6.1@" + testDigest},
		{Tacplus: "main", Commit: testCommit2, BuildImage: "ghcr.io/tacplus-dev/tacplus/build:20261128-336b3fa@" + testDigest},
	} {
		want.Depends = []LockedDepend{{Name: "eventbus", Version: MainVersion(testCommit2), Commit: testCommit2}, {Name: "kernel", Version: MainVersion(testCommit), Commit: testCommit}}
		dir := t.TempDir()
		if err := WriteLock(dir, want); err != nil {
			t.Fatal(err)
		}
		got, err := ReadLock(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Equal(want) {
			t.Fatalf("ReadLock = %+v, want %+v", *got, want)
		}
		if c, ok := got.DependCommit("kernel"); !ok || c != testCommit {
			t.Fatalf("DependCommit(kernel) = %q, %v", c, ok)
		}
		if _, ok := got.DependCommit("opa"); ok {
			t.Fatal("DependCommit(opa): opa is not locked")
		}
		other := *got
		other.Depends = []LockedDepend{want.Depends[0]}
		if other.Equal(want) {
			t.Fatal("locks of different depends must not be Equal")
		}
		path := filepath.Join(dir, LockFilename)
		for key, value := range map[string]string{"tacplus": want.Tacplus, "commit": want.Commit, "build_image": want.BuildImage} {
			// lock_get, verbatim.
			out, err := exec.Command("sed", "-n", `s/^`+key+`:[[:space:]]*"\{0,1\}\([^"[:space:]]*\)"\{0,1\}[[:space:]]*$/\1/p`, path).Output()
			if err != nil {
				t.Skipf("sed: %v", err)
			}
			if got := strings.TrimSpace(string(out)); got != value {
				t.Errorf("lock_get %s = %q, want %q (only the top-level key):\n%s", key, got, value, out)
			}
		}
	}
}
