// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestImageFrom(t *testing.T) {
	for _, tc := range []struct {
		name, image     string
		declaredRelease bool
		from, by        string
	}{
		{"beta", "r/beta@" + mainDigest, false, "release", ""},
		{GatewayService, "r/gateway@" + mainDigest, false, "release", ""},
		{GatewayService, "", true, "fleet", "gateway"},
		{GatewayService, "", false, "fleet", "gateway"},
		{"beta", "", false, "fleet", "images-source"},
		{"beta", "", true, "fleet", "fleet-built"},
	} {
		if from, by := imageFrom(tc.name, tc.image, tc.declaredRelease); from != tc.from || by != tc.by {
			t.Errorf("imageFrom(%q, %q, %t) = (%q, %q), want (%q, %q)", tc.name, tc.image, tc.declaredRelease, from, by, tc.from, tc.by)
		}
	}
}

func declareFleetBuilt(t *testing.T, repo, language, dockerfile string) {
	t.Helper()
	dir := strings.TrimPrefix(repo, "file://")
	write(t, filepath.Join(dir, "tacplus.yaml"), "language: "+language+"\nsrc: proto\noutput-dir: model\nfleet-built: true\n")
	if dockerfile != "" {
		write(t, filepath.Join(dir, "Dockerfile"), dockerfile)
	}
}

func TestBuildRecordsFleetBuiltDeclaration(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
	declareFleetBuilt(t, beta, "go", "FROM x@"+mainDigest+"\n")
	release(t, strings.TrimPrefix(beta, "file://"), "v1.2.11")
	lookup := releaseImage
	t.Cleanup(func() { releaseImage = lookup })
	releaseImage = func(repo, version string) (string, error) {
		if repo == beta {
			t.Errorf("releaseImage called for declared service beta at %s", version)
		}
		return lookup(repo, version)
	}
	manifest := filepath.Join(fl, ManifestFile)
	data := goldenRead(t, manifest)
	for _, tc := range []struct{ images, by, column string }{
		{"release", "fleet-built", "fleet (fleet-built)"},
		{"source", "images-source", "fleet (images-source)"},
	} {
		t.Run(tc.images, func(t *testing.T) {
			write(t, manifest, "images: "+tc.images+"\n"+data)
			res, err := Build(fl, filepath.Join(root, "out"))
			if err != nil {
				t.Fatal(err)
			}
			b := res.Lock.Services[1]
			if !b.FleetBuilt || b.Image != "" || b.ImageFrom != ImageFromFleet || b.FleetBuiltBy != tc.by || b.ImageColumn() != tc.column {
				t.Fatalf("beta lock = %+v, image column = %q", b, b.ImageColumn())
			}
			report, err := Check(fl)
			if err != nil {
				t.Fatal(err)
			}
			if a := report[1]; !a.FleetBuilt || a.ImageColumn() != tc.column || a.Stale() {
				t.Fatalf("check = %+v, image column = %q", a, a.ImageColumn())
			}
		})
	}
}

func TestBuildPinnedFleetBuiltDeclaration(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
	dir := strings.TrimPrefix(beta, "file://")
	declareFleetBuilt(t, beta, "rust", "FROM x@"+mainDigest+"\n")
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "declare fleet-built")
	commit := gitIn(t, dir, "rev-parse", "HEAD")
	image := mainImage("beta", commit)
	manifest := filepath.Join(fl, ManifestFile)
	data := goldenRead(t, manifest)
	for _, tc := range []struct{ images, record, image, from, by string }{
		{"release", ", image: " + image, "", ImageFromFleet, FleetBuiltByDeclared},
		{"release", "", "", ImageFromFleet, FleetBuiltByDeclared},
		{"source", ", image: " + image, image, ImageFromRelease, ""},
	} {
		t.Run(tc.images, func(t *testing.T) {
			write(t, filepath.Join(fl, ReleasesFile), "releases:\n  - {name: beta, commit: "+commit+tc.record+"}\n")
			write(t, manifest, "images: "+tc.images+"\n"+data)
			res, err := Build(fl, filepath.Join(root, "out"))
			if err != nil {
				t.Fatal(err)
			}
			b := res.Lock.Services[1]
			if !b.Pinned || b.Commit != commit || !b.FleetBuilt || b.Image != tc.image || b.ImageFrom != tc.from || b.FleetBuiltBy != tc.by {
				t.Fatalf("beta lock = %+v", b)
			}
			report, err := Check(fl)
			if err != nil {
				t.Fatal(err)
			}
			if a := report[1]; a.Pinned != "main-"+commit[:12] || a.Stale() {
				t.Fatalf("check = %+v, want current pin", a)
			}
		})
	}
}

func TestBuildRefusesMissingFleetImageInputs(t *testing.T) {
	for _, tc := range []struct {
		name, language, dockerfile string
		want                       []string
	}{
		{"no Dockerfile", "go", "", []string{"no Dockerfile at the repository root", "the fleet builds its image from the Dockerfile at its locked commit"}},
		{"base by tag", "java", "FROM x:latest\n", []string{"its Dockerfile names base image x:latest by tag", "pin it by digest"}},
		{"unsupported language", "typescript", "FROM x@" + mainDigest + "\n", []string{"no fleet image recipe", `"typescript"`, "go, rust, java"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			fl, beta := twoServiceFleet(t, root, "1.2")
			registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
			declareFleetBuilt(t, beta, tc.language, tc.dockerfile)
			dir := strings.TrimPrefix(beta, "file://")
			release(t, dir, "v1.2.11")
			// Later fixes on main must not satisfy a release's locked inputs.
			declareFleetBuilt(t, beta, "go", "FROM x@"+mainDigest+"\n")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-qm", "fix image inputs")
			_, err := Build(fl, filepath.Join(root, "out"))
			if err == nil || !strings.HasPrefix(err.Error(), `fleet: service "beta" 1.2.11 declares fleet-built: true: `) {
				t.Fatalf("error = %v, want refusal naming beta and its locked version", err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %v, want %q", err, want)
				}
			}
		})
	}
}
