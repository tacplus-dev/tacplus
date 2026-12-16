// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestTaggedReleaseGenerationInputs(t *testing.T) {
	root := t.TempDir()
	fl, beta, commit, src := unstampedCallerFleet(t, root)
	inputs, err := ReadGenerationInputs(src, &Scope{Files: []string{"services/alpha.proto", "services/beta.proto"}})
	if err != nil {
		t.Fatal(err)
	}
	repo := "file://" + filepath.Join(root, "alpha-repo")
	image, err := fakeImage(repo, "1.0.1")
	if err != nil {
		t.Fatal(err)
	}
	r := Release{Name: "alpha", Commit: commit, Image: image, GenerationInputs: inputs}
	writeRecord := func(records map[string][]Release) {
		t.Helper()
		b, err := yaml.Marshal(records)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(fl, ReleasesFile), string(b))
	}
	apply := func(record Release) {
		t.Helper()
		writeRecord(map[string][]Release{"tagged_releases": {record}})
	}
	apply(r)
	res, err := Build(fl, filepath.Join(root, "matched"))
	if err != nil {
		t.Fatal(err)
	}
	a := res.Lock.Services[0]
	if a.Pinned || a.Version != "1.0.1" || a.Commit != commit || a.Image != image {
		t.Fatalf("line selection changed: %+v", a)
	}
	if a.InputsDigest != inputs.InputsDigest {
		t.Errorf("tag evidence ignored: got %s, want %s", a.InputsDigest, inputs.InputsDigest)
	}
	list, err := Check(fl)
	if err != nil || len(list) == 0 || list[0].Name != "alpha" || list[0].Pinned != "" || list[0].Stale() {
		t.Fatalf("line freshness: %+v %v", list, err)
	}
	for _, tc := range []struct {
		name, want string
		edit       func(*Release)
	}{
		{"different service", "does not run", func(v *Release) { v.Name = "missing" }},
		{"different commit", "commit", func(v *Release) { v.Commit = commit[:12] + strings.Repeat("0", 28) }},
		{"different digest", "image", func(v *Release) { v.Image = "ghcr.io/test/alpha@sha256:" + strings.Repeat("ab", 32) }},
		{"different repository", "image", func(v *Release) { v.Image = strings.Replace(image, "/alpha@", "/beta@", 1) }},
		{"no inputs", "generation_inputs", func(v *Release) { v.GenerationInputs = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := r
			tc.edit(&bad)
			apply(bad)
			if tc.want == "commit" || tc.want == "image" {
				report, err := Check(fl)
				if err != nil || len(report) == 0 || report[0].Name != "alpha" || !report[0].Stale() || !report[0].TagMismatch {
					t.Fatalf("missing tag mismatch: %+v %v", report, err)
				}
			}
			if _, err := Build(fl, filepath.Join(root, "bad")); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("expected %s refusal, got %v", tc.want, err)
			}
		})
	}
	writeRecord(map[string][]Release{"releases": {r}, "tagged_releases": {r}})
	if _, err := ReadReleases(fl, &Manifest{Services: []ServiceSpec{{Name: "alpha"}}}); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("accepted ambiguous tag + main selection: %v", err)
	}
	apply(r)
	dir := strings.TrimPrefix(beta, "file://")
	path := filepath.Join(dir, "proto", "services", "beta.proto")
	original := goldenRead(t, path)
	write(t, path, strings.Replace(original, "string m = 1;", "string m = 1; int32 extra = 2;", 1))
	release(t, dir, "v1.2.12")
	if _, err := Build(fl, filepath.Join(root, "drift")); err == nil || !strings.Contains(err.Error(), "services/beta.proto") || !strings.Contains(err.Error(), "alpha") {
		t.Errorf("dependency drift: %v", err)
	}
	// Restore the dependency so only the selected tag changes.
	write(t, path, original)
	release(t, dir, "v1.2.13")
	write(t, filepath.Join(root, "alpha-repo", "README.md"), "next patch\n")
	release(t, filepath.Join(root, "alpha-repo"), "v1.0.2")
	list, err = Check(fl)
	if err != nil || len(list) == 0 || list[0].Name != "alpha" || list[0].Patch != "1.0.2" || !list[0].Stale() {
		t.Fatalf("new line patch hidden: %+v %v", list, err)
	}
	if _, err := Build(fl, filepath.Join(root, "moved")); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Errorf("stale release evidence reused: %v", err)
	}
	writeRecord(nil)
	if _, err := Build(fl, filepath.Join(root, "legacy")); err != nil {
		t.Fatal(err)
	}
}

func TestTaggedReleaseWithoutDependencies(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	inputs, err := ReadGenerationInputs(filepath.Join(root, "beta-repo", "proto"), &Scope{Files: []string{"services/beta.proto"}})
	if err != nil {
		t.Fatal(err)
	}
	image, err := fakeImage(beta, "1.2.9")
	if err != nil {
		t.Fatal(err)
	}
	r := Release{Name: "beta", Commit: commitOfTag(t, beta, "v1.2.9"), Image: image, GenerationInputs: inputs}
	data, err := yaml.Marshal(map[string][]Release{"tagged_releases": {r}})
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(fl, ReleasesFile), string(data))
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Lock.Services[1]; got.Name != "beta" || len(got.Depends) != 0 || got.InputsDigest != inputs.InputsDigest {
		t.Fatalf("beta lock: %+v", got)
	}
	report, err := Check(fl)
	if err != nil || len(report) < 2 || report[1].Name != "beta" || report[1].Stale() {
		t.Fatalf("beta check: %+v %v", report, err)
	}
}

// A tag record only verifies an image consumed by the fleet. The fleet's
// own source builds must neither take their commit from it nor use its image.
func TestTaggedReleaseIgnoresFleetBuiltImages(t *testing.T) {
	for _, mode := range []string{"gateway", "declared", "source"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			var fl, name string
			switch mode {
			case "gateway":
				fl, _ = gatewayFleet(t, "  webapp: {dir: web, title: Echo}\n", echoWebapp)
				name = GatewayService
			case "declared":
				fl, _, _, _ = unstampedCallerFleet(t, root)
				name = "beta"
			case "source":
				fl, _ = twoServiceFleet(t, root, "1.2")
				path := filepath.Join(fl, ManifestFile)
				write(t, path, "images: source\n"+goldenRead(t, path))
				name = "alpha"
			}
			digest := strings.Repeat("ab", 32)
			r := Release{Name: name, Commit: strings.Repeat("a", 40), Image: "ghcr.io/test/" + name + "@sha256:" + digest, GenerationInputs: &GenerationInputs{InputsDigest: digest, Contracts: map[string]string{"other.proto": digest}}}
			data, err := yaml.Marshal(map[string][]Release{"tagged_releases": {r}})
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(fl, ReleasesFile), string(data))
			res, err := Build(fl, filepath.Join(root, "out"))
			if err != nil {
				t.Fatal(err)
			}
			report, err := Check(fl)
			if err != nil {
				t.Fatal(err)
			}
			for i, s := range res.Lock.Services {
				if s.Name == name {
					if s.Image != "" || s.Pinned || s.Commit == r.Commit || s.InputsDigest == digest || report[i].Name != name || report[i].Stale() {
						t.Fatalf("consumed unused tag record: %+v %+v", s, report[i])
					}
					return
				}
			}
			t.Fatalf("missing service %s", name)
		})
	}
}
