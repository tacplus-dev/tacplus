// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/protosrc"
	"github.com/tacplus-dev/tacplus/pkg/registry"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// resolveDependencies turns tacplus.yaml `depends` entries into resolved proto
// directories, one per dependency, ready to merge into this generation.
//
// The authorities are the registries named by `registries:` in the project's
// own registry lock, found in the first resolved source dir, unioned. Each name
// is looked up there (service or vservice); its CONTRACT repo (where its proto
// lives, which need not be the implementation a fleet runs) is fetched at the
// entry's version (MAJOR.MINOR -> latest patch tag; none -> latest; main -> the
// commit mainCommit gives, which a build takes from tacplus.lock) and the
// repo's proto/ subdir convention applies as for any source.
//
// Resolution is transitive: a dependency's own tacplus.yaml `depends` are
// followed (a contract that imports another service's proto says so there), each
// name once. The first entry seen for a name wins its version, except that a
// later name@main is refused for a name already resolved at a line: what needs
// main's contract cannot generate against a tag's (an unversioned name is
// fetched at its default branch's head, main's). The names the
// project's own proto declares count as seen from the start: a dependency that
// depends back on the project is satisfied by the project's own sources, never
// by its published proto, which would collide with a checkout that changes it.
func resolveDependencies(depends []string, firstSourceDir string, mainCommit mainCommitFunc) ([]string, []func(), error) {
	if len(depends) == 0 {
		return nil, nil, nil
	}
	lock, err := registry.Load(firstSourceDir)
	if err != nil {
		return nil, nil, fmt.Errorf("depends: reading this project's registry lock: %w", err)
	}
	if !lock.IsLock() {
		return nil, nil, fmt.Errorf("depends: %s/registry.yaml names no registries (registries: [<url>, ...]); dependencies are resolved by registry name and need the authorities", firstSourceDir)
	}
	global, regCleanup, err := registry.LoadAuthorities(lock.Registries, func(ref string) (string, func(), error) {
		res, err := protosrc.Resolve(ref, "latest")
		if err != nil {
			return "", nil, err
		}
		return res.Dir, res.Cleanup, nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("depends: %w", err)
	}
	var dirs []string
	cleanups := []func(){regCleanup}
	runCleanups := func() {
		for _, c := range cleanups {
			c()
		}
	}
	type entry struct{ depend, via string }
	seen := declaredNames(firstSourceDir)
	atLine := map[string]bool{} // the fetched names resolved at a line
	var queue []entry
	for _, d := range depends {
		queue = append(queue, entry{d, ""})
	}
	for len(queue) > 0 {
		e := queue[0]
		queue = queue[1:]
		name, version := tacplusyaml.SplitDepend(e.depend)
		onMain := tacplusyaml.DependsOnMain(e.depend)
		if seen[name] {
			if onMain && atLine[name] {
				runCleanups()
				return nil, nil, fmt.Errorf("depends: %s needs %s@main, but %q is resolved at a line here: follow it at main (%s@main in this project's depends)", e.via, name, name, name)
			}
			continue
		}
		seen[name] = true
		atLine[name] = version != ""
		repo, ok := global.ContractOf(name)
		if !ok {
			runCleanups()
			return nil, nil, fmt.Errorf("depends: %q is not in any registry this project names (%s)", name, strings.Join(lock.Registries, ", "))
		}
		if repo == "" {
			runCleanups()
			return nil, nil, fmt.Errorf("depends: %q is registered without a contract; the registry must name where its proto lives", name)
		}
		tag := "latest"
		if version != "" {
			tag = version + ".latest"
		}
		if onMain {
			if mainCommit == nil {
				runCleanups()
				return nil, nil, fmt.Errorf("depends: %q follows main, and nothing here locks its commit", name)
			}
			if tag, err = mainCommit(name, repo, e.via); err != nil {
				runCleanups()
				return nil, nil, fmt.Errorf("depends: %w", err)
			}
		}
		dir, cleanup, err := resolveOneSource(repo, tag)
		if err != nil {
			runCleanups()
			return nil, nil, fmt.Errorf("depends: resolving %q from %s: %w", name, repo, err)
		}
		staged, stagedCleanup, err := stageDependency(dir)
		if err != nil {
			cleanup()
			runCleanups()
			return nil, nil, fmt.Errorf("depends: staging %q: %w", name, err)
		}
		zap.L().Info("resolved dependency", zap.String("name", name), zap.String("repo", repo), zap.String("tag", tag), zap.String("dir", filepath.Clean(dir)))
		dirs = append(dirs, staged)
		cleanups = append(cleanups, cleanup, stagedCleanup)
		transitive, err := dependsOf(dir)
		if err != nil {
			runCleanups()
			return nil, nil, fmt.Errorf("depends: reading %q's own depends: %w", name, err)
		}
		for _, d := range transitive {
			queue = append(queue, entry{d, name})
		}
	}
	return dirs, cleanups, nil
}

// mainCommitFunc returns the commit to fetch dependency name's contract repo
// at, for a name followed at main (reached through via's depends, "" for the
// project's own).
type mainCommitFunc func(name, repo, via string) (string, error)

// lockedMainCommits is the mainCommitFunc of a build: the commit tacplus.lock
// in projectDir locks for the name. A dependency the project itself follows
// at main without one is refused: a build never resolves a head for it. One
// only a dependency follows at main, which the project has not locked, is
// fetched as an unversioned name is, at its default branch's head: a
// dependency taking up name@main must not break the builds of every project
// that depends on it, and a project locks it by following it at main itself.
func lockedMainCommits(projectDir string) mainCommitFunc {
	return func(name, _, via string) (string, error) {
		lock, err := tacplusyaml.ReadLock(projectDir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if lock != nil {
			if commit, ok := lock.DependCommit(name); ok {
				return commit, nil
			}
		}
		if via != "" {
			zap.L().Warn("a dependency follows another at main, unlocked here: fetched at its head; to lock it, follow it at main in depends and run `tacplus pin`",
				zap.String("dependency", via), zap.String("name", name+"@main"))
			return "latest", nil
		}
		return "", fmt.Errorf("%s@main: %s locks no commit for it: run `tacplus pin` and commit %s", name, tacplusyaml.LockFilename, tacplusyaml.LockFilename)
	}
}

// dependsOf returns the `depends` of the tacplus.yaml that owns a resolved
// proto dir: beside it, or one level up when the repo keeps its proto under
// proto/. A contract with no tacplus.yaml depends on nothing further.
func dependsOf(protoDir string) ([]string, error) {
	for _, root := range []string{protoDir, filepath.Dir(protoDir)} {
		if !tacplusyaml.Exists(root) {
			continue
		}
		cfg, err := tacplusyaml.Read(root)
		if err != nil {
			return nil, err
		}
		return cfg.Depends, nil
	}
	return nil, nil
}

// stageDependency copies a dependency's proto tree into a temp dir without
// its dependencies.yaml, and with its registry lock reduced to wire facts
// (names, ids, slice fields). A dependency contributes its protos and the
// ids they are generated against; its language and tool pins, and its lock's
// metadata (which registries it names, where contracts live, visibility),
// are its own repo's business and must not collide with this project's.
func stageDependency(dir string) (string, func(), error) {
	staged, err := os.MkdirTemp("", "tacplus-dep-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(staged) }
	err = fsroot.Walk(dir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel != "." && d.Name()[0] == '.' {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "dependencies.yaml" {
			return nil
		}
		data, err := r.ReadFile(rel)
		if err != nil {
			return err
		}
		if rel == "registry.yaml" {
			data, err = wireOnlyLock(data)
			if err != nil {
				return fmt.Errorf("%s: %w", filepath.Join(dir, rel), err)
			}
		}
		dst := filepath.Join(staged, rel)
		if err := fsroot.MkdirAll(staged, filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return fsroot.WriteFile(staged, dst, data, 0o644)
	})
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return staged, cleanup, nil
}

// wireOnlyLock reduces a registry.yaml to the facts generation needs from a
// dependency: each entry's name, id or field_id, and slice fields. The
// `registries:`, `scope:`, `id_min:` keys and the contract/visibility notes
// are dropped so two locks that agree on the wire never collide on metadata.
func wireOnlyLock(data []byte) ([]byte, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	out := map[string]any{}
	keep := map[string]bool{"name": true, "id": true, "field_id": true, "tenant_slice_field": true, "project_slice_field": true}
	for _, section := range []string{"services", "vservices"} {
		list, ok := doc[section].([]any)
		if !ok {
			continue
		}
		var entries []any
		for _, e := range list {
			m, ok := e.(map[string]any)
			if !ok {
				continue
			}
			kept := map[string]any{}
			for k, v := range m {
				if keep[k] {
					kept[k] = v
				}
			}
			entries = append(entries, kept)
		}
		out[section] = entries
	}
	return yaml.Marshal(out)
}

// ProtoDirWithDepends returns a directory holding protoDir's protos together
// with the protos of the depends declared in the tacplus.yaml beside it (the
// project root is protoDir's parent). With no depends it returns protoDir
// itself. Used wherever a proto tree is scanned outside generation, so a
// proto that imports its dependencies' protos resolves.
func ProtoDirWithDepends(protoDir string) (string, func(), error) {
	noop := func() {}
	root := filepath.Dir(protoDir)
	if !tacplusyaml.Exists(root) {
		return protoDir, noop, nil
	}
	cfg, err := tacplusyaml.Read(root)
	if err != nil {
		return "", nil, err
	}
	if len(cfg.Depends) == 0 {
		return protoDir, noop, nil
	}
	depDirs, cleanups, err := resolveDependencies(cfg.Depends, protoDir, lockedMainCommits(root))
	if err != nil {
		return "", nil, err
	}
	cleanup := func() {
		for _, c := range cleanups {
			c()
		}
	}
	// A dependency contributes its protos to the scan, not its lock: the lock
	// being written is this tree's own.
	for _, d := range depDirs {
		_ = os.Remove(filepath.Join(d, "registry.yaml"))
	}
	merged, err := os.MkdirTemp("", "tacplus-scan-*")
	if err != nil {
		cleanup()
		return "", nil, err
	}
	all := append([]string{protoDir}, depDirs...)
	if err := protosrc.MergeSources(all, merged); err != nil {
		os.RemoveAll(merged)
		cleanup()
		return "", nil, fmt.Errorf("merging depends for scan: %w", err)
	}
	return merged, func() { os.RemoveAll(merged); cleanup() }, nil
}

// OwnDeclarations keeps, of the scanned names, those declared by files that
// live in protoDir itself (not in a merged dependency).
func OwnDeclarations(protoDir string, services, vservices []string) ([]string, []string) {
	own := declaredNames(protoDir)
	keep := func(in []string) []string {
		var out []string
		for _, n := range in {
			if own[n] {
				out = append(out, n)
			}
		}
		return out
	}
	return keep(services), keep(vservices)
}

// declaredNames returns the service and vservice names the .proto files under
// protoDir declare: each (spec.service) or (spec.vservice) name, and the
// package of a file that identifies its service by package.
func declaredNames(protoDir string) map[string]bool {
	own := map[string]bool{}
	_ = fsroot.Walk(protoDir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(rel, ".proto") {
			return nil
		}
		data, err := r.ReadFile(rel)
		if err != nil {
			return nil
		}
		src := string(data)
		for _, re := range []*regexp.Regexp{ownServiceNameRe, ownVServiceNameRe} {
			for _, m := range re.FindAllStringSubmatch(src, -1) {
				own[m[1]] = true
			}
		}
		// A (spec.service) option without a name, or no option at all on a
		// file that declares a gRPC service or a grpc_config, identifies the
		// service by its package, as the generator does.
		if ownServiceNoNameRe.MatchString(src) || ownServiceBlockRe.MatchString(src) || ownGrpcConfigRe.MatchString(src) {
			if pm := ownPackageRe.FindStringSubmatch(src); pm != nil {
				own[pm[1]] = true
			}
		}
		return nil
	})
	return own
}

var (
	ownServiceNameRe   = regexp.MustCompile(`(?s)\(\s*spec\.service\s*\)\s*=\s*\{[^}]*\bname\s*:\s*"([^"]+)"`)
	ownVServiceNameRe  = regexp.MustCompile(`(?s)\(\s*spec\.vservice\s*\)\s*=\s*\{[^}]*\bname\s*:\s*"([^"]+)"`)
	ownServiceNoNameRe = regexp.MustCompile(`(?s)\(\s*spec\.service\s*\)\s*=\s*\{[^}]*\}`)
	ownPackageRe       = regexp.MustCompile(`(?m)^\s*package\s+([A-Za-z_][\w.]*)\s*;`)
	ownServiceBlockRe  = regexp.MustCompile(`(?m)^\s*service\s+[A-Za-z_][A-Za-z0-9_]*\s*\{`)
	ownGrpcConfigRe    = regexp.MustCompile(`\(\s*spec\.grpc_config\s*\)`)
)

// ownServicePackage returns the proto package (first segment) of the service
// declared by the files in protoDir, when exactly one package declares one;
// "" when none does or several do.
func ownServicePackage(protoDir string) string {
	pkgs := map[string]bool{}
	_ = fsroot.Walk(protoDir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(rel, ".proto") {
			return nil
		}
		data, err := r.ReadFile(rel)
		if err != nil {
			return nil
		}
		src := string(data)
		if ownServiceNameRe.MatchString(src) || ownServiceNoNameRe.MatchString(src) || ownServiceBlockRe.MatchString(src) || ownGrpcConfigRe.MatchString(src) {
			if pm := ownPackageRe.FindStringSubmatch(src); pm != nil {
				pkgs[strings.SplitN(pm[1], ".", 2)[0]] = true
			}
		}
		return nil
	})
	if len(pkgs) != 1 {
		return ""
	}
	for p := range pkgs {
		return p
	}
	return ""
}

// declaresPackage reports whether any .proto under dir declares package pkg
// (first segment) and a service or grpc_config in it.
func declaresPackage(dir, pkg string) bool {
	found := false
	_ = fsroot.Walk(dir, func(r *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil || found || d.IsDir() || !strings.HasSuffix(rel, ".proto") {
			return nil
		}
		data, err := r.ReadFile(rel)
		if err != nil {
			return nil
		}
		src := string(data)
		pm := ownPackageRe.FindStringSubmatch(src)
		if pm == nil || strings.SplitN(pm[1], ".", 2)[0] != pkg {
			return nil
		}
		if ownServiceNameRe.MatchString(src) || ownServiceNoNameRe.MatchString(src) || ownServiceBlockRe.MatchString(src) || ownGrpcConfigRe.MatchString(src) {
			found = true
		}
		return nil
	})
	return found
}
