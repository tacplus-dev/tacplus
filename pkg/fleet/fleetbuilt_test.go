// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fleetBuiltFleet is alpha and beta, each released at v1.0.0, under one
// registry: alphaYAML and betaYAML are appended to their tacplus.yaml, and
// alphaEntry to alpha's registry entry (", fleet_built: ...", say).
func fleetBuiltFleet(t *testing.T, root, alphaYAML, betaYAML, alphaEntry string) (fleetDir, alpha, beta string) {
	t.Helper()
	reg := filepath.Join(root, "registry")
	a := serviceRepoID(t, root, "alpha", 101, reg, []string{"beta"})
	b := serviceRepoID(t, root, "beta", 102, reg, nil)
	for dir, extra := range map[string]string{a: alphaYAML, b: betaYAML} {
		p := filepath.Join(dir, "tacplus.yaml")
		data, _ := os.ReadFile(p)
		write(t, p, string(data)+extra)
	}
	alpha, beta = release(t, a, "v1.0.0"), release(t, b, "v1.0.0")
	write(t, filepath.Join(reg, "registry.yaml"), "scope: global\nservices:\n    - {name: alpha, id: 101, contract: "+alpha+alphaEntry+"}\n    - {name: beta, id: 102, contract: "+beta+"}\n")
	return fleetRepo(t, root, reg, "  - {name: alpha, version: \"1.0\", repo: "+alpha+"}\n  - {name: beta, version: \"1.0\", repo: "+beta+"}\n"), alpha, beta
}

// noImageFor fails the test when the build asks for repo's release image.
func noImageFor(t *testing.T, repo string) {
	t.Helper()
	releaseImage = func(r, version string) (string, error) {
		if r == repo {
			t.Errorf("releaseImage(%s, %s) called for a fleet-built service", r, version)
			return "", errors.New("not published")
		}
		return fakeImage(r, version)
	}
	t.Cleanup(func() { releaseImage = fakeImage })
}

// A service that declares itself fleet-built is locked by its tag's commit,
// with no image asked of any registry; the others run their release images,
// and fleet.lock says which and why.
func TestBuildLocksADeclaredFleetBuiltServiceByCommit(t *testing.T) {
	root := t.TempDir()
	fl, alpha, beta := fleetBuiltFleet(t, root, "states: all\nfleet-built: true\n", "", "")
	noImageFor(t, alpha)
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	a, b := res.Lock.Services[0], res.Lock.Services[1]
	if a.Image != "" || a.ImageFrom != ImageFromFleet || a.FleetBuiltBy != FleetBuiltByDeclaration || a.Commit != commitOfTag(t, alpha, "v1.0.0") {
		t.Fatalf("alpha = %+v, want image_from fleet by its declaration, at its tag's commit, with no image", a)
	}
	if want, _ := fakeImage(beta, "1.0.0"); b.Image != want || b.ImageFrom != ImageFromRelease || b.FleetBuiltBy != "" {
		t.Fatalf("beta = %+v, want its release image %s", b, want)
	}
	lock, _ := os.ReadFile(filepath.Join(fl, LockFile))
	for _, want := range []string{"image_from: fleet\n", "fleet_built_by: declaration\n", "image_from: release\n"} {
		if !strings.Contains(string(lock), want) {
			t.Errorf("%s lacks %q:\n%s", LockFile, want, lock)
		}
	}
}

// The registry carries the flag: a service its entry marks fleet-built is
// built by the fleet even before its own repo declares it.
func TestBuildTakesFleetBuiltFromTheRegistry(t *testing.T) {
	root := t.TempDir()
	fl, alpha, _ := fleetBuiltFleet(t, root, "states: all\n", "", ", fleet_built: \"holds every service's state\"")
	noImageFor(t, alpha)
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if a := res.Lock.Services[0]; a.Image != "" || a.ImageFrom != ImageFromFleet || a.FleetBuiltBy != FleetBuiltByRegistry {
		t.Fatalf("alpha = %+v, want image_from fleet by the registry", a)
	}
}

// A released image is never run against types it was not built with: a
// service whose generation reads the fleet (a whole scope, a caller list the
// fleet stamps) and that is not fleet-built is refused, by name and by what
// it reads, and no lock is written.
func TestBuildRefusesAReleaseImageForAServiceThatReadsTheFleet(t *testing.T) {
	root := t.TempDir()
	fl, _, _ := fleetBuiltFleet(t, root, "states: all\n", "", "")
	_, err := Build(fl, filepath.Join(root, "out"))
	if err == nil || !strings.Contains(err.Error(), `service "alpha"`) || !strings.Contains(err.Error(), "states: all") || !strings.Contains(err.Error(), "fleet-built: true") {
		t.Fatalf("err = %v, want alpha refused for states: all, naming the declaration", err)
	}
	if _, statErr := os.Stat(filepath.Join(fl, LockFile)); !os.IsNotExist(statErr) {
		t.Fatalf("a refused build must not write %s", LockFile)
	}

	// The same for a caller list the fleet stamps into the contract.
	root = t.TempDir()
	fl, _, beta := fleetBuiltFleet(t, root, "", "", "")
	betaDir := strings.TrimPrefix(beta, "file://")
	write(t, filepath.Join(betaDir, "proto", "services", "beta.proto"), `syntax = "proto3";
package beta;
import "sys/spec.proto";
option (spec.service) = {name: "beta"};
message PingRequest { string m = 1; }
service Beta {
  option (spec.service_s2s) = {auth_services_from_fleet: true};
  rpc Ping(PingRequest) returns (PingRequest);
}
`)
	release(t, betaDir, "v1.0.1")
	_, err = Build(fl, filepath.Join(root, "out"))
	if err == nil || !strings.Contains(err.Error(), `service "beta"`) || !strings.Contains(err.Error(), "beta.Beta") || !strings.Contains(err.Error(), "auth_services_from_fleet") {
		t.Fatalf("err = %v, want beta refused for beta.Beta's auth_services_from_fleet", err)
	}

	// Declared, it builds.
	write(t, filepath.Join(betaDir, "tacplus.yaml"), "language: go\nsrc: proto\noutput-dir: model\nfleet-built: true\n")
	release(t, betaDir, "v1.0.2")
	noImageFor(t, beta)
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if b := res.Lock.Services[1]; b.ImageFrom != ImageFromFleet || b.Image != "" {
		t.Fatalf("beta = %+v, want image_from fleet", b)
	}
}

// Under images: source every service is the fleet's to build, so nothing runs
// a released image and nothing is refused; fleet.lock says why.
func TestBuildUnderImagesSourceBuildsEveryService(t *testing.T) {
	releaseImage = func(repo, version string) (string, error) {
		t.Errorf("releaseImage(%s, %s) called for a source-built fleet", repo, version)
		return "", errors.New("not published")
	}
	t.Cleanup(func() { releaseImage = fakeImage })
	root := t.TempDir()
	fl, _, _ := fleetBuiltFleet(t, root, "states: all\n", "fleet-built: true\n", "")
	manifest := filepath.Join(fl, ManifestFile)
	data, _ := os.ReadFile(manifest)
	write(t, manifest, "images: source\n"+string(data))
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	// alpha is the fleet's because of images: source; beta, which declares
	// itself fleet-built, for its own reason.
	for i, by := range []string{FleetBuiltByImagesSource, FleetBuiltByDeclaration} {
		if s := res.Lock.Services[i]; s.ImageFrom != ImageFromFleet || s.FleetBuiltBy != by || s.Image != "" {
			t.Errorf("%s = %+v, want image_from fleet by %s", s.Name, s, by)
		}
	}
}

// A fleet-built service at a main release (releases.yaml) is locked at its
// commit like the gateway: the record's image was built without the fleet.
func TestBuildDropsAMainReleaseImageOfAFleetBuiltService(t *testing.T) {
	root := t.TempDir()
	fl, alpha, _ := fleetBuiltFleet(t, root, "states: all\nfleet-built: true\n", "", "")
	dir := strings.TrimPrefix(alpha, "file://")
	write(t, filepath.Join(dir, "NOTES"), "on main\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "on main")
	commit := gitIn(t, dir, "rev-parse", "HEAD")
	write(t, filepath.Join(fl, ReleasesFile), "releases:\n  - {name: alpha, commit: "+commit+", image: \""+mainImage("alpha", commit)+"\"}\n")
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if a := res.Lock.Services[0]; !a.Pinned || a.Commit != commit || a.Image != "" || a.ImageFrom != ImageFromFleet {
		t.Fatalf("alpha = %+v, want pinned at %s, image_from fleet, no image", a, commit)
	}
	report, err := Check(fl)
	if err != nil {
		t.Fatal(err)
	}
	if a := report[0]; a.Stale() || a.ImageFrom != ImageFromFleet {
		t.Fatalf("check = %+v, want alpha up to date and image_from fleet", a)
	}
}

// --check prints the lock's image_from and its reason.
func TestCheckReportsWhereEachImageComesFrom(t *testing.T) {
	root := t.TempDir()
	fl, _, _ := fleetBuiltFleet(t, root, "states: all\nfleet-built: true\n", "", "")
	report, err := Check(fl)
	if err != nil {
		t.Fatal(err)
	}
	if report[0].ImageFrom != "" {
		t.Fatalf("check before any lock = %+v, want no image_from", report[0])
	}
	if _, err := Build(fl, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if report, err = Check(fl); err != nil {
		t.Fatal(err)
	}
	if a, b := report[0], report[1]; a.ImageFrom != ImageFromFleet || a.FleetBuiltBy != FleetBuiltByDeclaration || b.ImageFrom != ImageFromRelease {
		t.Fatalf("check = %+v, %+v", a, b)
	}
	if got := report[0].ImageColumn(); got != "fleet (declaration)" {
		t.Fatalf("alpha's column = %q", got)
	}
	if got := report[1].ImageColumn(); got != "release" {
		t.Fatalf("beta's column = %q", got)
	}
}

func TestCheckDetectsChangedImageProvenance(t *testing.T) {
	root := t.TempDir()
	fl, _, _ := fleetBuiltFleet(t, root, "", "", "")
	if _, err := Build(fl, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(fl, ManifestFile)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	write(t, p, string(data)+"images: source\n")
	report, err := Check(fl)
	if err != nil {
		t.Fatal(err)
	}
	if !report[0].Stale() || report[0].ImageFrom != ImageFromFleet || report[0].FleetBuiltBy != FleetBuiltByImagesSource {
		t.Fatalf("check after images change = %+v", report[0])
	}
}

func TestCheckDetectsRegistryProvenanceChange(t *testing.T) {
	root := t.TempDir()
	fl, alpha, beta := fleetBuiltFleet(t, root, "", "", "")
	if _, err := Build(fl, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "registry", "registry.yaml"), "scope: global\nservices:\n    - {name: alpha, id: 101, contract: "+alpha+", fleet_built: holds state}\n    - {name: beta, id: 102, contract: "+beta+"}\n")
	report, err := Check(fl)
	if err != nil {
		t.Fatal(err)
	}
	if !report[0].Stale() || report[0].FleetBuiltBy != FleetBuiltByRegistry {
		t.Fatalf("check after registry change = %+v", report[0])
	}
}

func TestBuildReportsFleetReadBeforeMissingImage(t *testing.T) {
	root := t.TempDir()
	fl, _, _ := fleetBuiltFleet(t, root, "states: all\n", "", "")
	releaseImage = func(repo, version string) (string, error) { return "", errors.New("image unavailable") }
	t.Cleanup(func() { releaseImage = fakeImage })
	_, err := Build(fl, filepath.Join(root, "out"))
	if err == nil || !strings.Contains(err.Error(), `service "alpha"`) || !strings.Contains(err.Error(), "states: all") || !strings.Contains(err.Error(), "fleet-built: true") {
		t.Fatalf("err = %v, want actionable fleet-read refusal", err)
	}
}
