// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The declared services are deliberately interleaved with a release image
// and out of alphabetical order.
func imagesFleet(t *testing.T) (fl, out string) {
	t.Helper()
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	var registry, services strings.Builder
	registry.WriteString("scope: global\nservices:\n")
	for i, spec := range []struct{ name, language string }{
		{"writer", "rust"}, {"plain", ""}, {"api", "go"}, {"indexer", "java"},
	} {
		id := 101 + i
		dir := serviceRepoID(t, root, spec.name, id, reg, nil)
		var fleetBuilt string
		if spec.language != "" {
			declareFleetBuilt(t, dir, spec.language, "FROM base@"+mainDigest+"\n")
			fleetBuilt = ", fleet_built: " + fleetBuiltReason
		}
		if spec.language == "go" {
			write(t, filepath.Join(dir, "cmd", spec.name, "main.go"), "package main\n")
		}
		repo := release(t, dir, "v1.0.0")
		fmt.Fprintf(&registry, "  - {name: %s, id: %d, contract: %s%s}\n", spec.name, id, repo, fleetBuilt)
		fmt.Fprintf(&services, "  - {name: %s, version: \"1.0\", repo: %s}\n", spec.name, repo)
	}
	write(t, filepath.Join(reg, "registry.yaml"), registry.String())
	fl = fleetRepo(t, root, reg, services.String())
	manifest := filepath.Join(fl, ManifestFile)
	write(t, manifest, "images: release\n"+goldenRead(t, manifest))
	out = filepath.Join(root, "out")
	goldenBuild(t, fl, out)
	return fl, out
}

// Use the gateway's generator, Go and OCI fakes. Cargo and Maven produce
// service-specific artifacts, including Maven files that do not get locked.
func fakeServiceBuilds(t *testing.T) *fakeBuilds {
	t.Helper()
	f := &fakeBuilds{}
	withFakeBuilds(t, f, "linux")
	runStep = func(s Step) error {
		switch s.Args[0] {
		case "cargo":
			f.steps = append(f.steps, s)
			dir := filepath.Join(s.Dir, "target")
			if s.Args[1] == "zigbuild" {
				dir = filepath.Join(dir, s.Args[len(s.Args)-1])
			}
			write(t, filepath.Join(dir, "release", "writer"), "rust binary\n")
		case "mvn":
			f.steps = append(f.steps, s)
			for _, file := range []string{"target/nested/app.jar", "module/target/lib.jar", "target/original-app.jar", "elsewhere/skip.jar"} {
				write(t, filepath.Join(s.Dir, file), file+f.salt)
			}
		default:
			return f.run(s)
		}
		return nil
	}
	return f
}

func TestImagesBuildFromTheLockAndCheckOutputs(t *testing.T) {
	fl, out := imagesFleet(t)
	f := fakeServiceBuilds(t)
	opts := ImagesOptions{Platform: "linux/amd64"}
	built, err := Images(fl, out, opts)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := ReadLock(fl)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(built, lock.Built) || len(built) != 3 || len(f.steps) != 3*len(built) {
		t.Fatalf("built %+v, lock %+v, %d steps", built, lock.Built, len(f.steps))
	}
	for i, s := range []LockedService{lock.Services[0], lock.Services[2], lock.Services[3]} {
		g := built[i]
		work := filepath.Join(out, "images", s.Name)
		ctx := filepath.Join(work, "src")
		stamp := gitIn(t, strings.TrimPrefix(s.Repo, "file://"), "show", "-s", "--format=%ct", s.Commit)
		epoch := "SOURCE_DATE_EPOCH=" + stamp
		gen, recipe, image := f.steps[3*i], f.steps[3*i+1], f.steps[3*i+2]
		if gen.Dir != ctx || !slices.Equal(gen.Args, []string{"tacplus", "build", "--src", filepath.Join(out, "proto")}) || !hasEnv(gen, epoch) {
			t.Errorf("%s generate = %+v", s.Name, gen)
		}
		if g.Name != s.Name || g.Version != s.Version || g.Commit != s.Commit || g.Platform != opts.Platform ||
			g.BuildImage != os.Getenv("TACPLUS_BUILD_IMAGE") || !slices.Equal(g.BaseImages, []string{"base@" + mainDigest}) {
			t.Errorf("%s locked inputs = %+v", s.Name, g)
		}
		var args []string
		var outputs []LockedOutput
		switch s.Name {
		case "api", "writer":
			bin := filepath.Join(ctx, "bin", s.Name+"-linux-amd64")
			other := filepath.Join(ctx, "bin", s.Name)
			if s.Name == "api" {
				args = goStep(ctx, "./cmd/api", "linux", "amd64", bin).Args
				if !hasEnv(recipe, "GOARCH=amd64") || !hasEnv(recipe, "GOOS=linux") {
					t.Errorf("Go target environment = %v", recipe.Env)
				}
			} else {
				args = []string{"cargo", "zigbuild", "--release", "--locked", "--target", "x86_64-unknown-linux-musl"}
				other = filepath.Join(ctx, "target", "release", s.Name)
				if !hasEnv(recipe, rustEnv(ctx, s.Name)[0]) {
					t.Errorf("Rust environment = %v", recipe.Env)
				}
			}
			if a, b := goldenRead(t, bin), goldenRead(t, other); a != b {
				t.Errorf("%s binary copies differ", s.Name)
			} else {
				outputs = []LockedOutput{{Name: "binary", SHA256: sha256Hex([]byte(a))}}
			}
		case "indexer":
			args = []string{"mvn", "-B", "-q", "package", "-Dmaven.test.skip=true", "-Dproject.build.outputTimestamp=" + stamp}
			for _, path := range []string{"module/target/lib.jar", "target/nested/app.jar"} {
				outputs = append(outputs, LockedOutput{Name: "jar/" + path, SHA256: sha256Hex([]byte(path))})
			}
		}
		if recipe.Dir != ctx || !slices.Equal(args, recipe.Args) || !hasEnv(recipe, epoch) {
			t.Errorf("%s recipe = %+v, want %v at %s", s.Name, recipe, args, epoch)
		}
		if !slices.Equal(g.Outputs, outputs) {
			t.Errorf("%s outputs = %+v, want %+v", s.Name, g.Outputs, outputs)
		}
		wantImage := []string{"tacplus-image-build", "--platform", opts.Platform, "--build-arg", "VERSION=" + s.Version,
			"--build-arg", "VCS_REF=" + s.Commit, "--output", "type=oci,dest=" + filepath.Join(work, "image.tar") + ",rewrite-timestamp=true",
			"--metadata-file", filepath.Join(work, "image.json"), ctx}
		if image.Dir != work || !hasEnv(image, epoch) || !slices.Equal(image.Args, wantImage) {
			t.Errorf("%s image step = %+v, want %v", s.Name, image, wantImage)
		}
		sum, err := treeDigest(ctx)
		if err != nil || g.Image != "sha256:"+sum {
			t.Errorf("%s image = %s, want sha256:%s (%v)", s.Name, g.Image, sum, err)
		}
	}
	before := goldenRead(t, filepath.Join(fl, LockFile))
	if goldenRead(t, filepath.Join(out, "proto", LockFile)) != before {
		t.Fatal("images wrote different locks in the deployment repo and the merged tree")
	}
	goldenBuild(t, fl, out)
	tarPath := filepath.Join(out, "images", "indexer", "image.tar")
	lockedTar := goldenRead(t, tarPath)
	// A newer release must not reach a build until fleet build re-locks.
	release(t, strings.TrimPrefix(lock.Services[0].Repo, "file://"), "v1.0.1")
	opts.Check = true
	if _, err := Images(fl, out, opts); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	f.salt = "different"
	_, err = Images(fl, out, opts)
	if err == nil || !strings.Contains(err.Error(), "indexer: jar/module/target/lib.jar:") || !strings.Contains(err.Error(), "indexer: image:") {
		t.Errorf("changed jar: %v", err)
	}
	if goldenRead(t, tarPath) != lockedTar {
		t.Error("--check replaced the locked OCI archive")
	}
	for _, dir := range []string{fl, filepath.Join(out, "proto")} {
		if after := goldenRead(t, filepath.Join(dir, LockFile)); after != before {
			t.Errorf("unchanged re-lock or --check changed %s", filepath.Join(dir, LockFile))
		}
	}
	// A re-lock that does move invalidates the image records.
	if moved := goldenBuild(t, fl, out); len(moved.Built) != 0 {
		t.Errorf("re-lock kept obsolete image records: %+v", moved.Built)
	}
}

func TestImagesNativeRustRootGoAndMissingRecord(t *testing.T) {
	fl, out := imagesFleet(t)
	f := fakeServiceBuilds(t)
	lock, err := ReadLock(fl)
	if err != nil {
		t.Fatal(err)
	}
	// Pin api at a main commit whose main package lives at the root.
	s := &lock.Services[2]
	dir := strings.TrimPrefix(s.Repo, "file://")
	gitIn(t, dir, "mv", "cmd/api/main.go", "main.go")
	gitIn(t, dir, "commit", "-qm", "move main")
	s.Pinned, s.Commit = true, commitOf(dir)
	s.Version = "main-" + s.Commit[:12]
	if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
		t.Fatal(err)
	}
	_, err = Images(fl, out, ImagesOptions{Check: true})
	if err == nil || !strings.Contains(err.Error(), "api: missing built: entry") {
		t.Errorf("missing entry: %v", err)
	}
	if steps := f.stepsMatching("cargo"); len(steps) != 1 || !slices.Equal(steps[0].Args, []string{"cargo", "build", "--release", "--locked"}) {
		t.Errorf("native Rust = %+v", steps)
	}
	if steps := f.stepsMatching("go build"); len(steps) != 1 || steps[0].Args[len(steps[0].Args)-1] != "." {
		t.Errorf("root Go package = %+v", steps)
	}
}

func TestImagesRefuseMissingLockedInputs(t *testing.T) {
	for _, tc := range []struct{ name, language, dockerfile, want string }{
		{"missing Dockerfile", "go", "", "Dockerfile"},
		{"base by tag", "go", "FROM base:latest\n", "service api's Dockerfile names base image base:latest by tag"},
		{"missing tacplus.yaml", "", "FROM scratch\n", "tacplus.yaml"},
		{"unsupported language", "typescript", "FROM scratch\n", "no fleet image recipe for language \"typescript\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.language != "" {
				declareFleetBuilt(t, dir, tc.language, "")
			}
			if tc.dockerfile != "" {
				write(t, filepath.Join(dir, "Dockerfile"), tc.dockerfile)
			}
			repo := release(t, dir, "v1.0.0")
			s := LockedService{Name: "api", Repo: repo, Version: "1.0.0", Commit: commitOf(dir), FleetBuiltBy: FleetBuiltByDeclared}
			declareFleetBuilt(t, dir, "go", "FROM scratch\n")
			release(t, dir, "v1.0.1")
			fl, out := t.TempDir(), t.TempDir()
			write(t, filepath.Join(out, "proto", LockFile), "")
			if err := writeBuildLocks(&Lock{Services: []LockedService{s}}, fl, filepath.Join(out, "proto")); err != nil {
				t.Fatal(err)
			}
			f := fakeServiceBuilds(t)
			_, err := Images(fl, out, ImagesOptions{})
			for _, want := range []string{s.Name, s.Version, s.Commit, tc.want} {
				if err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("got %v, want %s", err, want)
				}
			}
			if len(f.steps) != 0 {
				t.Errorf("ran recipes with missing inputs: %+v", f.steps)
			}
		})
	}
}

func TestImagesRefuse(t *testing.T) {
	fl, out := imagesFleet(t)
	f := fakeServiceBuilds(t)
	refused := func(t *testing.T, opts ImagesOptions, want string) {
		t.Helper()
		if _, err := Images(fl, out, opts); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}
	t.Run("platform", func(t *testing.T) {
		refused(t, ImagesOptions{Platform: "darwin/arm64"}, "linux/amd64 or linux/arm64")
	})
	t.Run("build image", func(t *testing.T) {
		t.Setenv("TACPLUS_BUILD_IMAGE", "")
		t.Setenv("CI_JOB_IMAGE", "")
		refused(t, ImagesOptions{}, "TACPLUS_BUILD_IMAGE")
	})
	t.Run("stale merged tree", func(t *testing.T) {
		write(t, filepath.Join(out, "proto", LockFile), "# stale\n")
		refused(t, ImagesOptions{}, "is not the merged tree")
	})
	t.Run("no declared service", func(t *testing.T) {
		lock := &Lock{Services: []LockedService{
			{Name: GatewayService, FleetBuiltBy: FleetBuiltByGateway},
			{Name: "api", FleetBuilt: true, FleetBuiltBy: FleetBuiltByImagesSource},
		}}
		if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
			t.Fatal(err)
		}
		refused(t, ImagesOptions{}, "nothing to build: no service in fleet.lock declares fleet-built under images: release")
	})
	if len(f.steps) != 0 {
		t.Errorf("ran recipes before checking inputs: %+v", f.steps)
	}
}
