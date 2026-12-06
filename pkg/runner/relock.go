// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/protosrc"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// RelockMainDepends resolves, for the project in projectDir, the contract
// commit of every dependency it follows at main (name@main in depends or
// test-depends, and any a dependency followed that way follows at main in
// turn): the contract repo's main head, forward only. A locked commit the head
// is an ancestor of is kept, as `tacplus pin` keeps a tacplus main pin past
// main-green. old is what tacplus.lock locks now; the result is sorted by name
// and is what tacplus.lock must lock, and moves says, per name, what moved.
//
// A project that follows nothing at main, and locks nothing, is not resolved
// at all: pinning tacplus never needs the registry for it.
func RelockMainDepends(projectDir string, old []tacplusyaml.LockedDepend) ([]tacplusyaml.LockedDepend, []string, error) {
	data, err := os.ReadFile(filepath.Join(projectDir, tacplusyaml.Filename))
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	// Only the sourcing keys: the full config's floor is checked against the
	// running binary, and pin may move the project to another tacplus.
	var cfg tacplusyaml.Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", tacplusyaml.Filename, err)
	}
	depends := cfg.GenerationDepends()
	if err := tacplusyaml.CheckDepends(append(append([]string{}, cfg.Depends...), cfg.TestDepends...)); err != nil {
		return nil, nil, err
	}
	onMain := false
	for _, d := range depends {
		onMain = onMain || tacplusyaml.DependsOnMain(d)
	}
	if !onMain && len(old) == 0 {
		return nil, nil, nil
	}

	srcs := effectiveSources(Params{}, &cfg)
	if len(srcs) == 0 {
		return nil, nil, fmt.Errorf("%s: depends at main need the project's proto source (src:), whose registry.yaml names the registries", tacplusyaml.Filename)
	}
	src := srcs[0].Src
	if !protosrc.IsGitSource(src) && !filepath.IsAbs(src) {
		src = filepath.Join(projectDir, src)
	}
	firstDir, cleanup, err := resolveOneSource(src, "latest")
	if err != nil {
		return nil, nil, fmt.Errorf("resolving the project's proto source: %w", err)
	}
	defer cleanup()

	was := map[string]string{}
	for _, d := range old {
		was[d.Name] = d.Commit
	}
	locked := map[string]string{}
	var moves []string
	relock := func(name, repo, _ string) (string, error) {
		head, err := protosrc.MainHead(repo)
		if err != nil {
			return "", fmt.Errorf("%s@main: %w", name, err)
		}
		commit, prev := head, was[name]
		switch {
		case prev == "":
			moves = append(moves, fmt.Sprintf("%s: locked at %s", name, tacplusyaml.MainVersion(head)))
		case prev == head:
		default:
			past, err := protosrc.IsAncestor(repo, head, prev)
			if err != nil {
				return "", fmt.Errorf("%s@main: comparing the locked %s with main's %s: %w", name, prev, head, err)
			}
			if past {
				commit = prev
				moves = append(moves, fmt.Sprintf("%s: locked at %s, past main's %s: left as it is (a main lock moves forward only)", name, tacplusyaml.MainVersion(prev), tacplusyaml.MainVersion(head)))
			} else {
				moves = append(moves, fmt.Sprintf("%s: %s -> %s%s", name, tacplusyaml.MainVersion(prev), tacplusyaml.MainVersion(head), compareURL(repo, prev, head)))
			}
		}
		locked[name] = commit
		return commit, nil
	}
	_, cleanups, err := resolveDependencies(depends, firstDir, relock)
	for _, c := range cleanups {
		c()
	}
	if err != nil {
		return nil, nil, err
	}
	var out []tacplusyaml.LockedDepend
	for name, commit := range locked {
		out = append(out, tacplusyaml.LockedDepend{Name: name, Version: tacplusyaml.MainVersion(commit), Commit: commit})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	for _, d := range old {
		if _, ok := locked[d.Name]; !ok {
			moves = append(moves, fmt.Sprintf("%s: no longer followed at main: unlocked", d.Name))
		}
	}
	sort.Strings(moves)
	return out, moves, nil
}

// compareURL is " (<forge>/compare/<old>...<new>)" for a contract on
// github.com, "" elsewhere.
func compareURL(repo, from, to string) string {
	base := strings.TrimSuffix(repo, ".git")
	if !strings.HasPrefix(base, "https://github.com/") {
		return ""
	}
	return fmt.Sprintf(" (%s/compare/%s...%s)", base, from, to)
}
