// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/buildinfo"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// A main build (#1154) publishes no binary: it is built from source at its
// commit, which git verifies (the commit names its tree), the way `just
// build` builds it, stamped main-<12 hex> and the commit. images/tacplus.sh
// builds a main pin the same way.

// A var so tests can point it at a local repository.
var mainSourceURL = "https://github.com/" + upgradeRepo + ".git"

const buildinfoPkg = "github.com/tacplus-dev/tacplus/pkg/buildinfo"

// upgradeTarget is the --version upgrade resolves: the flag, else main when
// the running binary is a main build (it follows main), else "" (its line).
func upgradeTarget(flag string) string {
	if flag == "" && strings.HasPrefix(buildinfo.Version, tacplusyaml.Main+"-") {
		return tacplusyaml.Main
	}
	return flag
}

// buildMain builds tacplus at commit from mainSourceURL into out. It needs git
// and Go (with protoc and protoc-gen-go for the generate step, as the build
// image has them).
func buildMain(commit, out string) error {
	if !mainCommitRe.MatchString(commit) {
		return fmt.Errorf("main build %q: not a 40-hex commit", commit)
	}
	src, err := os.MkdirTemp("", "tacplus-main-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	run := func(env []string, name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), env...)
		if o, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, strings.TrimSpace(string(o)))
		}
		return nil
	}
	if err := run(nil, "git", "init", "-q"); err != nil {
		return err
	}
	if err := run(nil, "git", "fetch", "-q", "--depth", "1", mainSourceURL, commit); err != nil {
		return fmt.Errorf("fetching tacplus %s: %w", commit, err)
	}
	if err := run(nil, "git", "checkout", "-q", "--detach", commit); err != nil {
		return err
	}
	goEnv := []string{"GOFLAGS=", "GOWORK=off", "CGO_ENABLED=0"}
	if err := run(goEnv, "go", "generate", "./pkg/internal/proto/spec/..."); err != nil {
		return fmt.Errorf("building tacplus %s: %w", commit, err)
	}
	ldflags := fmt.Sprintf("-s -w -X %[1]s.Version=%[2]s -X %[1]s.GitSha=%[3]s -X %[1]s.BuildID=%[3]s", buildinfoPkg, tacplusyaml.MainVersion(commit), commit)
	tmp := filepath.Join(src, ".tacplus")
	if err := run(goEnv, "go", "build", "-trimpath", "-ldflags", ldflags, "-o", tmp, "."); err != nil {
		return fmt.Errorf("building tacplus %s: %w", commit, err)
	}
	data, err := os.ReadFile(tmp)
	if err != nil {
		return err
	}
	return os.WriteFile(out, data, 0o755)
}

// upgradeMain replaces the running binary with main's newest green build.
func upgradeMain(token, current string) error {
	commit, err := mainGreenCommit(token)
	if err != nil {
		return err
	}
	if buildinfo.GitSha == commit {
		fmt.Printf("tacplus %s is main's newest green build already.\n", buildinfo.Version)
		return nil
	}
	fmt.Printf("Building tacplus %s (%s, main's newest green build) from source...\n", tacplusyaml.MainVersion(commit), commit)
	tmp, err := os.CreateTemp(filepath.Dir(current), ".tacplus-upgrade-*")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpName := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpName)
	if err := buildMain(commit, tmpName); err != nil {
		return err
	}
	if err := install(tmpName, current); err != nil {
		return err
	}
	fmt.Printf("Successfully upgraded to %s.\n", tacplusyaml.MainVersion(commit))
	return nil
}
