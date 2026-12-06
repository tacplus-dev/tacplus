// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// gitRun runs git in dir and returns its trimmed output.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commitKernel writes kernel's contract with the given rpcs and commits it on
// main, returning the commit.
func commitKernel(t *testing.T, repo string, rpcs ...string) string {
	t.Helper()
	proto := "syntax = \"proto3\";\npackage kernel;\nservice Mint {\n"
	for _, r := range rpcs {
		proto += "  // rpc " + r + "\n"
	}
	writeFile(t, filepath.Join(repo, "proto", "services", "kernel.proto"), proto+"}\n")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-q", "-m", strings.Join(rpcs, " "))
	return gitRun(t, repo, "rev-parse", "HEAD")
}

// mainFixture is kernel's contract repo (tag v0.2.0, then main moving on),
// eventbus's contract (a plain directory whose own depends are given), the
// registry naming both, and a consumer project whose tacplus.yaml depends as
// given. It returns the consumer's directory, kernel's repo, and the commit
// of v0.2.0.
func mainFixture(t *testing.T, consumerDepends, eventbusDepends string) (string, string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	t.Setenv("HOME", t.TempDir()) // the proto cache
	root := t.TempDir()
	kernel := filepath.Join(root, "kernel")
	writeFile(t, filepath.Join(kernel, "proto", "dependencies.yaml"), "{}\n")
	writeFile(t, filepath.Join(kernel, "proto", "registry.yaml"), "services:\n    - {name: kernel, id: 8}\n")
	gitRun(t, kernel, "init", "-q", "-b", "main")
	tagged := commitKernel(t, kernel, "Mint")
	gitRun(t, kernel, "tag", "v0.2.0")

	eventbus := filepath.Join(root, "eventbus")
	writeFile(t, filepath.Join(eventbus, "tacplus.yaml"), "language: java\noutput-dir: out\ndepends: "+eventbusDepends+"\n")
	writeFile(t, filepath.Join(eventbus, "proto", "dependencies.yaml"), "{}\n")
	writeFile(t, filepath.Join(eventbus, "proto", "registry.yaml"), "services:\n    - {name: eventbus, id: 18}\n")
	writeFile(t, filepath.Join(eventbus, "proto", "services", "eventbus.proto"), "syntax = \"proto3\";\npackage eventbus;\n")

	global := filepath.Join(root, "registry")
	writeFile(t, filepath.Join(global, "registry.yaml"), "scope: global\nservices:\n    - {name: kernel, id: 8, contract: file://"+kernel+", visibility: public}\n    - {name: eventbus, id: 18, contract: "+eventbus+", visibility: public}\n")

	consumer := filepath.Join(root, "gateway")
	writeFile(t, filepath.Join(consumer, "tacplus.yaml"), "language: go\noutput-dir: out\nsrc: proto\ndepends: "+consumerDepends+"\n")
	writeFile(t, filepath.Join(consumer, "proto", "dependencies.yaml"), "{}\n")
	writeFile(t, filepath.Join(consumer, "proto", "registry.yaml"), "registries: ["+global+"]\nservices:\n    - {name: gateway, id: 20}\n")
	return consumer, kernel, tagged
}

// generate resolves the consumer's depends as a build does and returns the
// staged kernel.proto.
func generateKernel(t *testing.T, consumer string, depends ...string) (string, error) {
	t.Helper()
	dirs, cleanups, err := resolveDependencies(depends, filepath.Join(consumer, "proto"), lockedMainCommits(consumer))
	defer func() {
		for _, c := range cleanups {
			c()
		}
	}()
	if err != nil {
		return "", err
	}
	for _, d := range dirs {
		if data, err := os.ReadFile(filepath.Join(d, "services", "kernel.proto")); err == nil {
			return string(data), nil
		}
	}
	t.Fatalf("no kernel.proto among %v", dirs)
	return "", nil
}

func writeDependsLock(t *testing.T, dir string, depends []tacplusyaml.LockedDepend) {
	t.Helper()
	l := tacplusyaml.Lock{Tacplus: "2.8.1", BuildImage: "ghcr.io/tacplus-dev/tacplus/build:2.8.1@sha256:" + strings.Repeat("0", 64), Depends: depends}
	if err := tacplusyaml.WriteLock(dir, l); err != nil {
		t.Fatal(err)
	}
}

// kernel@main generates against exactly the commit tacplus.lock locks, never
// a head; relocking moves it to main's head. A line stays its newest tag.
func TestDependsAtMainFollowTheLock(t *testing.T) {
	consumer, kernel, _ := mainFixture(t, "[kernel@main]", "[]")
	first := commitKernel(t, kernel, "Mint", "MintTraceToken")

	if _, err := generateKernel(t, consumer, "kernel@main"); err == nil || !strings.Contains(err.Error(), "locks no commit") || !strings.Contains(err.Error(), "tacplus pin") {
		t.Fatalf("kernel@main without a lock: err = %v, want the refusal saying to run tacplus pin", err)
	}

	depends, moves, err := RelockMainDepends(consumer, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []tacplusyaml.LockedDepend{{Name: "kernel", Version: tacplusyaml.MainVersion(first), Commit: first}}
	if len(depends) != 1 || depends[0] != want[0] {
		t.Fatalf("relock = %+v, want %+v", depends, want)
	}
	if len(moves) != 1 || !strings.Contains(moves[0], "kernel: locked at "+tacplusyaml.MainVersion(first)) {
		t.Fatalf("moves = %q", moves)
	}
	writeDependsLock(t, consumer, depends)

	// Main moves on; the build stays at the locked commit.
	second := commitKernel(t, kernel, "Mint", "MintTraceToken", "AuthorizeTraceWatch")
	got, err := generateKernel(t, consumer, "kernel@main")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "MintTraceToken") || strings.Contains(got, "AuthorizeTraceWatch") {
		t.Fatalf("generated against another commit than the locked %s:\n%s", first, got)
	}

	// Relocking moves forward to main's head and says from where to where.
	depends, moves, err = RelockMainDepends(consumer, depends)
	if err != nil {
		t.Fatal(err)
	}
	if len(depends) != 1 || depends[0].Commit != second {
		t.Fatalf("relock = %+v, want kernel at %s", depends, second)
	}
	if len(moves) != 1 || !strings.Contains(moves[0], tacplusyaml.MainVersion(first)+" -> "+tacplusyaml.MainVersion(second)) {
		t.Fatalf("moves = %q", moves)
	}
	writeDependsLock(t, consumer, depends)
	if got, err := generateKernel(t, consumer, "kernel@main"); err != nil || !strings.Contains(got, "AuthorizeTraceWatch") {
		t.Fatalf("after relocking: %v\n%s", err, got)
	}

	// Relocking again moves nothing.
	if again, moves, err := RelockMainDepends(consumer, depends); err != nil || len(again) != 1 || again[0] != depends[0] || len(moves) != 0 {
		t.Fatalf("relock at main's head = %+v, %q, %v; want unchanged, nothing moved", again, moves, err)
	}

	// A line stays exactly as it was: the line's newest tag, whatever the lock.
	got, err = generateKernel(t, consumer, "kernel@0.2")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "MintTraceToken") {
		t.Fatalf("kernel@0.2 must be v0.2.0's contract, not main's:\n%s", got)
	}
}

// A main lock moves forward only: a lock past main's head (main rewound) is
// left as it is.
func TestDependsAtMainRelockForwardOnly(t *testing.T) {
	consumer, kernel, _ := mainFixture(t, "[kernel@main]", "[]")
	first := commitKernel(t, kernel, "Mint", "MintTraceToken")
	second := commitKernel(t, kernel, "Mint", "MintTraceToken", "AuthorizeTraceWatch")
	locked := []tacplusyaml.LockedDepend{{Name: "kernel", Version: tacplusyaml.MainVersion(second), Commit: second}}
	gitRun(t, kernel, "reset", "-q", "--hard", first)

	depends, moves, err := RelockMainDepends(consumer, locked)
	if err != nil {
		t.Fatal(err)
	}
	if len(depends) != 1 || depends[0].Commit != second {
		t.Fatalf("relock = %+v, want kernel left at %s", depends, second)
	}
	if len(moves) != 1 || !strings.Contains(moves[0], "forward only") {
		t.Fatalf("moves = %q", moves)
	}
}

// A dependency that follows kernel at main brings kernel at main: unlocked
// here it is fetched at its head, as an unversioned name is (eventbus taking
// up kernel@main must not break its dependents' builds); once the consumer
// follows kernel at main itself, relocking locks it and the build takes the
// lock. A consumer that resolves kernel at a line is refused rather than
// generated against a tag's contract the dependency cannot use. A name no
// longer followed at main is unlocked.
func TestDependsAtMainTransitive(t *testing.T) {
	consumer, kernel, _ := mainFixture(t, "[eventbus]", "[kernel@main]")
	head := commitKernel(t, kernel, "Mint", "MintTraceToken")

	if got, err := generateKernel(t, consumer, "eventbus"); err != nil || !strings.Contains(got, "MintTraceToken") {
		t.Fatalf("an unlocked kernel@main through eventbus is fetched at main's head: %v\n%s", err, got)
	}
	if got, err := generateKernel(t, consumer, "kernel", "eventbus"); err != nil || !strings.Contains(got, "MintTraceToken") {
		t.Fatalf("kernel unversioned here, kernel@main through eventbus: %v\n%s", err, got)
	}
	if _, err := generateKernel(t, consumer, "kernel@0.2", "eventbus"); err == nil || !strings.Contains(err.Error(), "resolved at a line") {
		t.Fatalf("kernel@0.2 here, kernel@main through eventbus: err = %v", err)
	}

	writeFile(t, filepath.Join(consumer, "tacplus.yaml"), "language: go\noutput-dir: out\nsrc: proto\ndepends: [eventbus]\ntest-depends: [kernel@main]\n")
	stale := tacplusyaml.LockedDepend{Name: "opa", Version: tacplusyaml.MainVersion(head), Commit: head}
	depends, moves, err := RelockMainDepends(consumer, []tacplusyaml.LockedDepend{stale})
	if err != nil {
		t.Fatal(err)
	}
	if len(depends) != 1 || depends[0].Name != "kernel" || depends[0].Commit != head {
		t.Fatalf("relock = %+v, want kernel alone at %s", depends, head)
	}
	if strings.Join(moves, "\n") != "kernel: locked at "+tacplusyaml.MainVersion(head)+"\nopa: no longer followed at main: unlocked" {
		t.Fatalf("moves = %q", moves)
	}
	writeDependsLock(t, consumer, depends)
	commitKernel(t, kernel, "Mint", "MintTraceToken", "AuthorizeTraceWatch")
	for _, order := range [][]string{{"eventbus", "kernel@main"}, {"kernel@main", "eventbus"}} {
		got, err := generateKernel(t, consumer, order...)
		if err != nil || !strings.Contains(got, "MintTraceToken") || strings.Contains(got, "AuthorizeTraceWatch") {
			t.Fatalf("%v with kernel@main locked at %s: %v\n%s", order, head, err, got)
		}
	}
}

// A project that follows nothing at main and locks nothing is not resolved:
// pinning tacplus never needs the registry for it.
func TestRelockMainDependsNothingAtMain(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "tacplus.yaml"), "language: go\noutput-dir: out\nsrc: proto\ndepends: [kernel, opa@0.3]\n")
	depends, moves, err := RelockMainDepends(dir, nil)
	if err != nil || depends != nil || moves != nil {
		t.Fatalf("RelockMainDepends = %v, %v, %v; want nothing, without resolving", depends, moves, err)
	}
	writeFile(t, filepath.Join(dir, "tacplus.yaml"), "language: go\noutput-dir: out\ndepends: [kernel@main, kernel@0.2]\n")
	if _, _, err := RelockMainDepends(dir, nil); err == nil || !strings.Contains(err.Error(), "never both") {
		t.Fatalf("a name at main and at a line: err = %v", err)
	}
}
