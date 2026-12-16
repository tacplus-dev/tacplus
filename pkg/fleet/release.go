// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// A deployment that rolls a service to its main release, rather than its
// line's newest tag, names it in releases.yaml beside fleet.yaml: the commit
// main was green at and the image built from it, by digest, as the release
// record tacplus-dev/build publishes gives them (#981). The service is locked
// at that commit as it would be at a tag's: its contract, depends,
// contributions and inputs digest are all read there. Under images: source
// the fleet builds the image from the commit itself, so the entry may give
// none. The file is the deployment's, written by a job from the records;
// fleet.yaml keeps the lines a human chose.

// ReleasesFile is the file beside the manifest naming main releases and optional tag evidence.
const ReleasesFile = "releases.yaml"

// Release is a main pin or evidence for the release a line selects.
type Release struct {
	Tagged           bool              `yaml:"-"` // evidence only, never selects a release
	Name             string            `yaml:"name"`
	Commit           string            `yaml:"commit"`
	Image            string            `yaml:"image"`
	GenerationInputs *GenerationInputs `yaml:"generation_inputs,omitempty"`
}

// Version is what fleet.lock records for a main release: main-<12 hex>, the
// tag the release's image carries.
func (r Release) Version() string { return "main-" + r.Commit[:12] }

var (
	fingerprintRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitRe      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	// digestImageRe is an image by digest: a name, an optional tag, and
	// @sha256:<64 hex>.
	digestImageRe = regexp.MustCompile(`^([^@\s]+)@sha256:[0-9a-f]{64}$`)
)

// ReadReleases reads releases.yaml in dir, keyed by service name; none when
// there is no file. Each release names a service m runs, once, at a full
// commit, with an image by digest whose tag, when it has one, is the
// commit's main-<12 hex>: the record's two lines must belong together. A
// fleet that builds its own images (images: source) may omit the image.
// The gateway is always built locally. Other release-mode omissions require
// fleet context, supplied by Build and Check.
// tagged_releases supplies evidence for a normally selected tag. It must
// match the selected commit and canonical repository@digest exactly.
func ReadReleases(dir string, m *Manifest) (map[string]Release, error) {
	return readReleases(dir, m, nil)
}

func readReleases(dir string, m *Manifest, fleetBuilt func(Release) bool) (map[string]Release, error) {
	data, err := os.ReadFile(filepath.Join(dir, ReleasesFile))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fleet: %w", err)
	}
	var f struct {
		Releases []Release `yaml:"releases"`
		Tagged   []Release `yaml:"tagged_releases"`
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("fleet: parsing %s: %w", ReleasesFile, err)
	}
	runs := map[string]bool{}
	for _, s := range m.Services {
		runs[s.Name] = true
	}
	out := map[string]Release{}
	for i, r := range append(f.Releases, f.Tagged...) {
		field := "releases"
		if i >= len(f.Releases) {
			r.Tagged = true
			field = "tagged_releases"
			i -= len(f.Releases)
		}
		switch {
		case !runs[r.Name]:
			return nil, fmt.Errorf("fleet: %s: %s[%d] names %q, which %s does not run", ReleasesFile, field, i, r.Name, ManifestFile)
		case out[r.Name] != Release{}:
			return nil, fmt.Errorf("fleet: %s names %q twice", ReleasesFile, r.Name)
		case r.Tagged && r.GenerationInputs == nil:
			return nil, fmt.Errorf("fleet: %s: tagged service %q requires generation_inputs", ReleasesFile, r.Name)
		case !commitRe.MatchString(r.Commit):
			return nil, fmt.Errorf("fleet: %s: service %q: commit %q must be the full commit, 40 hex", ReleasesFile, r.Name, r.Commit)
		}
		if m.Images != ImagesSource && r.Name != GatewayService && r.GenerationInputs != nil {
			if err := r.GenerationInputs.validate(); err != nil {
				return nil, fmt.Errorf("fleet: %s: service %q: generation_inputs: %w", ReleasesFile, r.Name, err)
			}
		}
		if !r.Tagged && r.Image == "" && (m.Images == ImagesSource || r.Name == GatewayService || fleetBuilt != nil && fleetBuilt(r)) {
			out[r.Name] = r
			continue
		}
		im := digestImageRe.FindStringSubmatch(r.Image)
		if im == nil {
			return nil, fmt.Errorf("fleet: %s: service %q: image %q must be by digest, <name>@sha256:<64 hex>", ReleasesFile, r.Name, r.Image)
		}
		name := im[1]
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if r.Tagged && strings.Contains(name, ":") {
			return nil, fmt.Errorf("fleet: %s: service %q: tagged evidence needs an image by digest without a tag", ReleasesFile, r.Name)
		}
		if _, tag, ok := strings.Cut(name, ":"); ok && tag != r.Version() {
			return nil, fmt.Errorf("fleet: %s: service %q: image %s is tagged %s, not %s: it is not commit %s's release", ReleasesFile, r.Name, r.Image, tag, r.Version(), r.Commit)
		}
		out[r.Name] = r
	}
	return out, nil
}

// Tag selection and image lookup are independent of the supplied record.
func (r Release) checkTag(commit, image string) error {
	if r.Commit != commit {
		return fmt.Errorf("%s commit differs from the selected tag", ReleasesFile)
	}
	if r.Image != image {
		return fmt.Errorf("%s image differs from the selected tag", ReleasesFile)
	}
	return nil
}

func (g *GenerationInputs) validate() error {
	if !fingerprintRe.MatchString(g.InputsDigest) {
		return fmt.Errorf("inputs_digest must be a lowercase SHA-256")
	}
	if len(g.Contracts) == 0 {
		return fmt.Errorf("contracts must name the descriptor inputs")
	}
	for _, name := range slices.Sorted(maps.Keys(g.Contracts)) {
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || !strings.HasSuffix(name, ".proto") {
			return fmt.Errorf("invalid descriptor path %q", name)
		}
		if !fingerprintRe.MatchString(g.Contracts[name]) {
			return fmt.Errorf("contract %q must have a lowercase SHA-256", name)
		}
	}
	return nil
}

// Compare both directions, since a dependency can be added or removed as well
// as changed. Only the supplied release record describes the published image.
func (g *GenerationInputs) compare(actual *GenerationInputs) error {
	for _, name := range slices.Sorted(maps.Keys(g.Contracts)) {
		if _, ok := actual.Contracts[name]; !ok {
			return fmt.Errorf("contract %q is absent from the fleet scope", name)
		}
		if actual.Contracts[name] != g.Contracts[name] {
			return fmt.Errorf("contract %q differs from the released image", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(actual.Contracts)) {
		if _, ok := g.Contracts[name]; !ok {
			return fmt.Errorf("contract %q is absent from the released image", name)
		}
	}
	if g.InputsDigest != actual.InputsDigest {
		return fmt.Errorf("generation inputs_digest differs from the released image")
	}
	return nil
}
