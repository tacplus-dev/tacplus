// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// LockedImage records the inputs and outputs of one declared service's image.
type LockedImage struct {
	Name          string `yaml:"name"`
	LockedGateway `yaml:",inline"`
}

// ImagesOptions are tacplus fleet images' flags.
type ImagesOptions struct {
	Check    bool
	Platform string // linux/amd64 or linux/arm64, defaulting to the host
}

// Images builds the services declared fleet-built in fleet.lock, in lock
// order. Check rebuilds in a temporary directory and compares the digests.
func Images(manifestDir, outDir string, opts ImagesOptions) ([]LockedImage, error) {
	lock, err := readImageLock(manifestDir)
	if err != nil {
		return nil, err
	}
	var services []LockedService
	// A declared name must be the only entry of that name, whatever the other
	// entry's kind and whichever comes first: the name keys the work directory
	// and the built: record.
	entries := make(map[string]int)
	for _, s := range lock.Services {
		entries[s.Name]++
	}
	seen := make(map[string]struct{})
	for _, s := range lock.Services {
		if s.FleetBuiltBy == FleetBuiltByDeclared {
			if !nameRe.MatchString(s.Name) {
				return nil, fmt.Errorf("fleet: invalid service name %q in %s", s.Name, LockFile)
			}
			if _, ok := seen[s.Name]; ok {
				return nil, fmt.Errorf("fleet: duplicate declared fleet-built service name %q in %s", s.Name, LockFile)
			}
			seen[s.Name] = struct{}{}
			services = append(services, s)
		}
	}
	for _, s := range services {
		if entries[s.Name] > 1 {
			return nil, fmt.Errorf("fleet: declared fleet-built service name %q conflicts with another %q entry in %s", s.Name, s.Name, LockFile)
		}
	}
	for _, s := range services {
		if s.Image != "" || s.ImageFrom == ImageFromRelease {
			return nil, fmt.Errorf("fleet: declared fleet-built service %q also specifies a release image or release image source in %s", s.Name, LockFile)
		}
	}
	if len(services) == 0 {
		return nil, fmt.Errorf("fleet: nothing to build: no service in fleet.lock declares fleet-built under images: release")
	}
	protoDir, err := mergedProtoDir(manifestDir, outDir)
	if err != nil {
		return nil, err
	}
	if hostOS != "linux" {
		return nil, fmt.Errorf("fleet: service images build on Linux, in the build image (host is %s)", hostOS)
	}
	arch, err := imageArch(opts.Platform, "a service image")
	if err != nil {
		return nil, err
	}
	buildImage, err := buildImageDigest()
	if err != nil {
		return nil, err
	}

	root := filepath.Join(filepath.Dir(protoDir), "images")
	if opts.Check {
		root, err = os.MkdirTemp(filepath.Dir(protoDir), "images-check-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(root)
	}
	var built []LockedImage
	for _, s := range services {
		work := filepath.Join(root, s.Name)
		b := imageBuild{protoDir: protoDir, work: work, ctx: filepath.Join(work, "src"), arch: arch}
		img, err := b.serviceImage(&s, buildImage)
		if err != nil {
			return nil, fmt.Errorf("fleet: service %q %s at %s: %w", s.Name, s.Version, s.Commit, err)
		}
		built = append(built, LockedImage{Name: s.Name, LockedGateway: *img})
	}
	if opts.Check {
		if diffs := diffImages(lock.Built, built); len(diffs) > 0 {
			return nil, fmt.Errorf("fleet: service images rebuilt differently from %s:\n  %s", LockFile, strings.Join(diffs, "\n  "))
		}
		return built, nil
	}
	lock.Built = built
	if err := writeBuildLocks(lock, manifestDir, protoDir); err != nil {
		return nil, err
	}
	return built, nil
}

func diffImages(locked, built []LockedImage) []string {
	was := make(map[string]*LockedGateway, len(locked))
	var diffs []string
	for i := range locked {
		image := &locked[i]
		if was[image.Name] != nil {
			diffs = append(diffs, image.Name+": duplicate built: entry")
		}
		was[image.Name] = &image.LockedGateway
	}
	for _, image := range built {
		if old := was[image.Name]; old != nil {
			for _, diff := range diffGateway(old, &image.LockedGateway) {
				diffs = append(diffs, image.Name+": "+diff)
			}
			delete(was, image.Name)
		} else {
			diffs = append(diffs, image.Name+": missing built: entry")
		}
	}
	for name := range was {
		diffs = append(diffs, name+": unexpected built: entry")
	}
	slices.Sort(diffs)
	return diffs
}

func (b *imageBuild) serviceImage(s *LockedService, buildImage string) (*LockedGateway, error) {
	if err := os.RemoveAll(b.work); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.work, 0o755); err != nil {
		return nil, err
	}
	source, err := checkoutImage(s, b.ctx, "service "+s.Name+"'s")
	if err != nil {
		return nil, err
	}
	cfg, err := tacplusyaml.Read(b.ctx)
	if err != nil {
		return nil, err
	}
	build, err := fleetImageRecipe(cfg.Language)
	if err != nil {
		return nil, err
	}
	gen := b.generate(b.ctx)
	gen.Env = append(gen.Env, source.epoch)
	if err := runStep(gen); err != nil {
		return nil, err
	}
	if err := build(b, s.Name, source.epoch); err != nil {
		return nil, err
	}
	// A COPY of the whole checkout must not bake clone-local paths, index
	// timestamps or reflogs into the image.
	if err := os.RemoveAll(filepath.Join(b.ctx, ".git")); err != nil {
		return nil, err
	}
	return b.buildOCI(s, source, buildImage)
}

func (b *imageBuild) goService(name, epoch string) error {
	pkg := "."
	if fi, err := os.Stat(filepath.Join(b.ctx, "cmd", name)); err == nil && fi.IsDir() {
		pkg = "./cmd/" + name
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	bin := filepath.Join(b.ctx, "bin", name+"-linux-"+b.arch)
	step := goStep(b.ctx, pkg, "linux", b.arch, bin)
	step.Env = append(step.Env, epoch)
	if err := runStep(step); err != nil {
		return err
	}
	return b.place(bin, "bin/"+name, "binary")
}

func (b *imageBuild) rustService(name, epoch string) error {
	bin, err := b.rustBinary(b.ctx, name, epoch)
	if err != nil {
		return err
	}
	if b.arch != hostArch {
		if err := copyFile(bin, filepath.Join(b.ctx, "target", "release", name)); err != nil {
			return err
		}
	}
	return b.place(bin, "bin/"+name+"-linux-"+b.arch, "binary")
}

func (b *imageBuild) javaService(_ string, epoch string) error {
	stamp := strings.TrimPrefix(epoch, "SOURCE_DATE_EPOCH=")
	if err := runStep(Step{Dir: b.ctx, Env: []string{epoch}, Args: []string{
		"mvn", "-B", "-q", "package", "-Dmaven.test.skip=true", "-Dproject.build.outputTimestamp=" + stamp,
	}}); err != nil {
		return err
	}
	return fsroot.Walk(b.ctx, func(root *os.Root, rel string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return fs.SkipDir
		}
		path := filepath.ToSlash(rel)
		if d.IsDir() || !strings.HasSuffix(path, ".jar") || strings.HasPrefix(d.Name(), "original-") || !strings.Contains("/"+path, "/target/") {
			return nil
		}
		f, err := root.Open(rel)
		if err != nil {
			return err
		}
		defer f.Close()
		sum, err := readerDigest(f)
		if err == nil {
			b.outputs = append(b.outputs, LockedOutput{Name: "jar/" + path, SHA256: sum})
		}
		return err
	})
}
