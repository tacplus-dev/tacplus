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
			dockerfile := "FROM base@" + mainDigest + "\n"
			if spec.language == "go" {
				// Like OPA, lock the same literal base via its global default.
				dockerfile = "ARG BASE_IMAGE=base@" + mainDigest + "\nFROM ${BASE_IMAGE}\n"
			}
			declareFleetBuilt(t, dir, spec.language, dockerfile)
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

func TestImagesCheckRejectsStaleServiceCommit(t *testing.T) {
	fl, out := imagesFleet(t)
	fakeServiceBuilds(t)
	opts := ImagesOptions{Platform: "linux/amd64"}
	if _, err := Images(fl, out, opts); err != nil {
		t.Fatal(err)
	}
	opts.Check = true
	if _, err := Images(fl, out, opts); err != nil {
		t.Fatalf("--check with unchanged inputs: %v", err)
	}

	lock, err := ReadLock(fl)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(lock.Services, func(s LockedService) bool { return s.Name == "api" })
	if idx < 0 {
		t.Fatal("api missing from fleet lock")
	}
	// Advance api's locked release while keeping the previous built record.
	api := &lock.Services[idx]
	recordedCommit := api.Commit
	release(t, strings.TrimPrefix(api.Repo, "file://"), "v1.0.1")
	api.Version = "1.0.1"
	api.Commit = commitOfTag(t, api.Repo, "v1.0.1")
	if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
		t.Fatal(err)
	}
	_, err = Images(fl, out, opts)
	// The diagnostic compares the retained built entry in fleet.lock with the check rebuild.
	want := fmt.Sprintf("api: commit: locked %s, built %s", recordedCommit, api.Commit)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "api: image:") {
		t.Fatalf("--check after updating api's locked release = %v, want %q and an api image difference", err, want)
	}
}

func TestImagesRejectDuplicateDeclaredNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		check bool
	}{
		{name: "build"},
		{name: "check", check: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl, out := imagesFleet(t)
			lock, err := ReadLock(fl)
			if err != nil {
				t.Fatal(err)
			}
			// writer is the first declared service in the fixture.
			lock.Services = append(lock.Services, lock.Services[0])
			if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(fl, LockFile)
			lockBefore := goldenRead(t, lockPath)
			write(t, filepath.Join(out, "images", "writer", "image.tar"), "existing OCI archive\n")
			outBefore, err := treeDigest(out)
			if err != nil {
				t.Fatal(err)
			}

			f := fakeServiceBuilds(t)
			built, err := Images(fl, out, ImagesOptions{Check: tc.check, Platform: "linux/amd64"})
			if err == nil || !strings.Contains(err.Error(), `duplicate declared fleet-built service name "writer" in fleet.lock`) {
				t.Errorf("Images returned %v, want duplicate writer error", err)
			}
			if len(built) != 0 || len(f.steps) != 0 {
				t.Errorf("built %+v, ran %d build steps", built, len(f.steps))
			}
			if after := goldenRead(t, lockPath); after != lockBefore {
				t.Errorf("Images changed %s", lockPath)
			}
			outAfter, err := treeDigest(out)
			if err != nil {
				t.Fatal(err)
			}
			if outAfter != outBefore {
				t.Errorf("Images changed the output tree at %s", out)
			}
		})
	}
}

func TestImagesRejectDeclaredNameSharedWithReleaseOnlyEntry(t *testing.T) {
	for _, tc := range []struct {
		name            string
		check, declared bool // declared: the declared writer comes first
	}{
		{name: "build declared first", declared: true},
		{name: "build release-only first"},
		{name: "check declared first", check: true, declared: true},
		{name: "check release-only first", check: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl, out := imagesFleet(t)
			lock, err := ReadLock(fl)
			if err != nil {
				t.Fatal(err)
			}
			// writer is declared fleet-built and plain is release-only.
			if lock.Services[0].FleetBuiltBy != FleetBuiltByDeclared || lock.Services[1].FleetBuiltBy == FleetBuiltByDeclared {
				t.Fatalf("fixture services = %+v", lock.Services[:2])
			}
			releaseOnly := lock.Services[1]
			releaseOnly.Name = lock.Services[0].Name
			if tc.declared {
				lock.Services = append(lock.Services, releaseOnly)
			} else {
				lock.Services = append([]LockedService{releaseOnly}, lock.Services...)
			}
			if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(fl, LockFile)
			lockBefore := goldenRead(t, lockPath)
			write(t, filepath.Join(out, "images", "writer", "image.tar"), "existing OCI archive\n")
			outBefore, err := treeDigest(out)
			if err != nil {
				t.Fatal(err)
			}

			f := fakeServiceBuilds(t)
			built, err := Images(fl, out, ImagesOptions{Check: tc.check, Platform: "linux/amd64"})
			if err == nil || !strings.Contains(err.Error(), `declared fleet-built service name "writer" conflicts with another "writer" entry in fleet.lock`) {
				t.Errorf("Images returned %v, want conflicting writer error", err)
			}
			if len(built) != 0 || len(f.steps) != 0 {
				t.Errorf("built %+v, ran %d build steps", built, len(f.steps))
			}
			if after := goldenRead(t, lockPath); after != lockBefore {
				t.Errorf("Images changed %s", lockPath)
			}
			outAfter, err := treeDigest(out)
			if err != nil {
				t.Fatal(err)
			}
			if outAfter != outBefore {
				t.Errorf("Images changed the output tree at %s", out)
			}
		})
	}
}

func TestImagesRejectDeclaredServiceWithReleaseImageSelection(t *testing.T) {
	for _, tc := range []struct {
		name        string
		image, from bool
	}{
		{name: "release image and source", image: true, from: true},
		{name: "release image without source", image: true},
		{name: "release source without image", from: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl, out := imagesFleet(t)
			lock, err := ReadLock(fl)
			if err != nil {
				t.Fatal(err)
			}
			writer, plain := &lock.Services[0], lock.Services[1]
			if writer.Name != "writer" || writer.FleetBuiltBy != FleetBuiltByDeclared || plain.Name != "plain" || plain.Image == "" {
				t.Fatalf("fixture services = %+v", lock.Services[:2])
			}
			writer.ImageFrom = ""
			if tc.from {
				writer.ImageFrom = ImageFromRelease
			}
			if tc.image {
				writer.Image = plain.Image
			}
			if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
				t.Fatal(err)
			}
			lockPath := filepath.Join(fl, LockFile)
			lockBefore := goldenRead(t, lockPath)
			write(t, filepath.Join(out, "images", "writer", "image.tar"), "existing OCI archive\n")
			outBefore, err := treeDigest(out)
			if err != nil {
				t.Fatal(err)
			}

			for _, mode := range []struct {
				name  string
				check bool
			}{
				{name: "build"},
				{name: "check", check: true},
			} {
				t.Run(mode.name, func(t *testing.T) {
					f := fakeServiceBuilds(t)
					built, err := Images(fl, out, ImagesOptions{Check: mode.check, Platform: "linux/amd64"})
					want := `declared fleet-built service "writer" also specifies a release image or release image source in fleet.lock`
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("Images returned %v, want %q", err, want)
					}
					if len(built) != 0 || len(f.steps) != 0 {
						t.Errorf("built %+v, ran %d build steps", built, len(f.steps))
					}
					if after := goldenRead(t, lockPath); after != lockBefore {
						t.Errorf("Images changed %s", lockPath)
					}
					outAfter, err := treeDigest(out)
					if err != nil {
						t.Fatal(err)
					}
					if outAfter != outBefore {
						t.Errorf("Images changed the output tree at %s", out)
					}
				})
			}
		})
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
	// Older locks can omit image_from for a declared fleet-built service.
	lock.Services[0].ImageFrom = ""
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
