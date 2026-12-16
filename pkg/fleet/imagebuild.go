// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// imageBuild holds the directories, platform and outputs of one OCI build.
type imageBuild struct {
	protoDir string
	work     string
	ctx      string
	arch     string
	outputs  []LockedOutput
}

func readImageLock(manifestDir string) (*Lock, error) {
	lock, err := ReadLock(manifestDir)
	if err != nil {
		return nil, fmt.Errorf("fleet: %w; run tacplus fleet build first", err)
	}
	return lock, nil
}

// mergedProtoDir returns the absolute path used by generation after checking
// that the merged tree and the deployment repo carry the same lock.
func mergedProtoDir(manifestDir, outDir string) (string, error) {
	out, err := filepath.Abs(outDir)
	if err != nil {
		return "", err
	}
	protoDir := filepath.Join(out, "proto")
	path := filepath.Join(manifestDir, LockFile)
	mine, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if theirs, err := os.ReadFile(filepath.Join(protoDir, LockFile)); err != nil || !bytes.Equal(mine, theirs) {
		return "", fmt.Errorf("fleet: %s is not the merged tree of %s: run tacplus fleet build (--out %s) first", protoDir, path, outDir)
	}
	return protoDir, nil
}

func imageArch(platform, image string) (string, error) {
	if platform == "" {
		platform = "linux/" + hostArch
	}
	platforms := []string{"linux/amd64", "linux/arm64"}
	if !slices.Contains(platforms, platform) {
		return "", fmt.Errorf("fleet: --platform %s: %s builds for %s", platform, image, strings.Join(platforms, " or "))
	}
	return strings.TrimPrefix(platform, "linux/"), nil
}

// buildImageRe is an image by digest.
var buildImageRe = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

func buildImageDigest() (string, error) {
	buildImage := os.Getenv("TACPLUS_BUILD_IMAGE")
	if buildImage == "" {
		buildImage = os.Getenv("CI_JOB_IMAGE")
	}
	if !buildImageRe.MatchString(buildImage) {
		return "", fmt.Errorf("fleet: name the build image this runs in, by digest, as TACPLUS_BUILD_IMAGE (ghcr.io/tacplus-dev/tacplus/build@sha256:...): the lock records it as an input (got %q)", buildImage)
	}
	return buildImage, nil
}

type imageSource struct {
	epoch      string
	dockerfile []byte
	bases      []string
}

func checkoutImage(s *LockedService, dir, whose string) (*imageSource, error) {
	if err := checkout(s.Repo, s.ref(), s.Commit, dir); err != nil {
		return nil, fmt.Errorf("%s: %w", s.Name, err)
	}
	epoch, err := commitTime(dir)
	if err != nil {
		return nil, err
	}
	dockerfile, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil {
		return nil, fmt.Errorf("%s v%s: %w", s.Name, s.Version, err)
	}
	bases, err := baseImages(whose, string(dockerfile))
	if err != nil {
		return nil, err
	}
	return &imageSource{epoch: epoch, dockerfile: dockerfile, bases: bases}, nil
}

// generate is the step every part starts with: tacplus build against the
// fleet's merged protos.
func (b *imageBuild) generate(dir string) Step {
	// The merged tree has no git identity of its own. Do not let the
	// generator stamp the enclosing fleet HEAD into a service binary:
	// committing the image lock would change the next rebuild.
	ceiling := filepath.Dir(b.protoDir)
	if existing := os.Getenv("GIT_CEILING_DIRECTORIES"); existing != "" {
		ceiling += string(os.PathListSeparator) + existing
	}
	return Step{Dir: dir, Args: []string{"tacplus", "build", "--src", b.protoDir},
		Env: []string{"GIT_CEILING_DIRECTORIES=" + ceiling}}
}

// rustBinary builds natively on the host arch and uses a static musl target
// when cross-compiling. It returns the binary where cargo wrote it.
func (b *imageBuild) rustBinary(dir, name, epoch string) (string, error) {
	args, built := []string{"cargo", "build", "--release", "--locked"}, filepath.Join(dir, "target", "release", name)
	if b.arch != hostArch {
		triple := rustTriples["linux/"+b.arch]
		args, built = []string{"cargo", "zigbuild", "--release", "--locked", "--target", triple}, filepath.Join(dir, "target", triple, "release", name)
	}
	if err := runStep(Step{Dir: dir, Env: append(rustEnv(dir, name), epoch), Args: args}); err != nil {
		return "", err
	}
	return built, nil
}

// place copies a built file or directory into the context at rel and records
// its digest as name.
func (b *imageBuild) place(src, rel, name string) error {
	dst := filepath.Join(b.ctx, filepath.FromSlash(rel))
	fi, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("fleet: %s: %w", name, err)
	}
	var sum string
	if fi.IsDir() {
		if err := copyTree(src, dst); err != nil {
			return err
		}
		sum, err = treeDigest(dst)
	} else {
		if err := copyFile(src, dst); err != nil {
			return err
		}
		sum, err = fileDigest(dst)
	}
	if err != nil {
		return err
	}
	b.outputs = append(b.outputs, LockedOutput{Name: name, SHA256: sum})
	return nil
}

// buildOCI packages the context and records BuildKit's image digest along
// with the inputs and the sorted outputs of the service's recipe.
func (b *imageBuild) buildOCI(s *LockedService, source *imageSource, buildImage string) (*LockedGateway, error) {
	// Use the Dockerfile whose base images we checked at checkout.
	if err := os.WriteFile(filepath.Join(b.ctx, "Dockerfile"), source.dockerfile, 0o644); err != nil {
		return nil, err
	}
	platform := "linux/" + b.arch
	meta := filepath.Join(b.work, "image.json")
	if err := runStep(Step{Dir: b.work, Env: []string{source.epoch}, Args: []string{"tacplus-image-build",
		"--platform", platform,
		"--build-arg", "VERSION=" + s.Version, "--build-arg", "VCS_REF=" + s.Commit,
		"--output", "type=oci,dest=" + filepath.Join(b.work, "image.tar") + ",rewrite-timestamp=true",
		"--metadata-file", meta, b.ctx}}); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(meta)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("fleet: %s: %w", meta, err)
	}
	digest, _ := m["containerimage.digest"].(string)
	if !strings.HasPrefix(digest, "sha256:") {
		return nil, fmt.Errorf("fleet: %s records no image digest", meta)
	}
	sort.Slice(b.outputs, func(i, j int) bool { return b.outputs[i].Name < b.outputs[j].Name })
	return &LockedGateway{Version: s.Version, Commit: s.Commit, Platform: platform, BuildImage: buildImage,
		BaseImages: source.bases, Outputs: b.outputs, Image: digest}, nil
}
