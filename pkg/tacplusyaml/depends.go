// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package tacplusyaml

import (
	"fmt"
	"regexp"
	"strings"
)

// A service declares the services it calls in tacplus.yaml by registry name:
//
//	depends:
//	  - llmproxy        # latest
//	  - weather@1.2     # the latest patch of 1.2 (a floor-and-minor, never a patch pin)
//	  - kernel@main     # kernel's main, at the commit tacplus.lock locks
//	  - kernel@main     # kernel's main, at the commit tacplus.lock locks
//
// Generation resolves each name through the global registry the project's
// registry lock names (`global:` in proto/registry.yaml) to the repo that
// declares it, fetches that repo's proto tree at the version, and merges it
// into this generation, so the (spec.grpc_s2s_client) declared in proto has
// a proto to generate its client from. Only direct dependencies are fetched:
// following them transitively is the fleet build's job.
//
// `test-depends` lists services only the project's tests use (stratum's server
// tests exercise the record plane over letsencrypt's record). They join a
// local generation exactly like depends, so the tests compile, and nowhere
// else: they are not the contract, so a fleet build does not scope the
// service by them, does not digest them, and a dependent does not inherit
// them. Image builds skip tests, so nothing is missing there.
//
// Until the first external release a consumer that needs what only a
// dependency's main has says so per dependency, `name@main` (tacplus-dev/roadmap:
// decisions/release-cycle-2026-12-01.md, rule 5; as `tacplus: main` follows
// tacplus main, #1154). Generation then fetches the dependency's contract at
// exactly the commit tacplus.lock locks for the name (LockedDepend), and
// `tacplus pin` moves that commit to the contract repo's main head, forward
// only. A main contract is taken to be at or past every line, so `name@main`
// has no floor: SplitDepend reports it unversioned, which is what the fleet's
// closure check reads.

var dependRe = regexp.MustCompile(`^([a-z][a-z0-9_-]*)(?:@(\d+\.\d+|main))?$`)

// CheckDepends rejects malformed dependency entries: a name must be a registry
// name, and a version, when given, is MAJOR.MINOR only, or main. A name given
// twice is refused, and by name when one says a line and the other main.
func CheckDepends(depends []string) error {
	seen := map[string]string{}
	for _, d := range depends {
		d = strings.TrimSpace(d)
		m := dependRe.FindStringSubmatch(d)
		if m == nil {
			return fmt.Errorf("%s: depends entry %q must be a registry name, optionally @MAJOR.MINOR (never a patch) or @main", Filename, d)
		}
		if prev, ok := seen[m[1]]; ok {
			if (prev == Main) != (m[2] == Main) {
				return fmt.Errorf("%s: depends names %q both at main and not (%q, %q): a dependency follows main or a line, never both", Filename, m[1], m[1]+at(prev), d)
			}
			return fmt.Errorf("%s: depends names %q twice", Filename, m[1])
		}
		seen[m[1]] = m[2]
	}
	return nil
}

// at is the @version suffix of a depends entry, "" when unversioned.
func at(version string) string {
	if version == "" {
		return ""
	}
	return "@" + version
}

// SplitDepend returns the registry name and the MAJOR.MINOR version ("" when
// unversioned, and for name@main: a main contract satisfies every floor) of
// one depends entry. It assumes CheckDepends has passed.
func SplitDepend(d string) (name, version string) {
	m := dependRe.FindStringSubmatch(strings.TrimSpace(d))
	if m == nil {
		return strings.TrimSpace(d), ""
	}
	if m[2] == Main {
		return m[1], ""
	}
	return m[1], m[2]
}

// DependsOnMain reports whether a depends entry follows the dependency's main
// (name@main). It assumes CheckDepends has passed.
func DependsOnMain(d string) bool {
	m := dependRe.FindStringSubmatch(strings.TrimSpace(d))
	return m != nil && m[2] == Main
}

// GenerationDepends is what a local generation resolves and merges: depends
// and test-depends, each once.
func (c *Config) GenerationDepends() []string {
	seen := map[string]bool{}
	var out []string
	for _, d := range append(append([]string{}, c.Depends...), c.TestDepends...) {
		name, _ := SplitDepend(d)
		if !seen[name] {
			seen[name] = true
			out = append(out, d)
		}
	}
	return out
}
