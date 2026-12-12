// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

const testFleetbox = "us-docker.pkg.dev/acme/tacplus/fleetbox:0.1.0@sha256:" + "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0"

// boxService is serviceRepoID whose tacplus.yaml is kind: service with the
// given depends and box: section (none when box is empty), and files, released
// at v0.1.0.
func boxService(t *testing.T, root, name string, id int, reg string, depends []string, box string, files map[string]string) string {
	t.Helper()
	dir := serviceRepoID(t, root, name, id, reg, nil)
	cfg := "language: go\nsrc: proto\noutput-dir: model\nkind: service\n"
	if len(depends) > 0 {
		cfg += "depends: [" + strings.Join(depends, ", ") + "]\n"
	}
	if box != "" {
		cfg += "box:\n" + box
	}
	write(t, filepath.Join(dir, "tacplus.yaml"), cfg)
	for p, content := range files {
		write(t, filepath.Join(dir, p), content)
	}
	return release(t, dir, "v0.1.0")
}

const (
	kernelBox  = "  copy: [{from: /app/kernel.jar, to: /opt/kernel/kernel.jar}]\n  binary: /usr/bin/java\n  args: [\"-jar\", \"/opt/kernel/kernel.jar\", \"--config\", \"{config}\"]\n  ports: [5701]\n  readiness: {tcp: {port: 5701}, timeout_seconds: 180}\n  config: {}\n"
	gatewayBox = "  copy:\n    - {from: /usr/local/bin/gateway, to: /opt/gateway/gateway}\n    - {from: /opt/tacplus/webapp, to: /opt/tacplus/webapp}\n  binary: /opt/gateway/gateway\n  ports: [8443]\n  readiness: {http: {port: 8443, path: /healthz}}\n"
	echoBox    = "  copy: [{from: /usr/local/bin/echo, to: /opt/echo/echo}]\n  binary: /opt/echo/echo\n  args: [\"--secrets\", \"{secrets}\"]\n  ports: [9001]\n  config: {secrets: echo}\n"
	betaBox    = "  copy: [{from: /usr/local/bin/beta, to: /opt/beta/beta}]\n  binary: /opt/beta/beta\n  ports: [9002]\n  stop_timeout_seconds: 30\n"
)

// boxFleet is a fleet of the kernel (which declares a dependency on beta),
// the gateway, echo (depending on beta) and beta, each with the box given
// (the defaults above for any not in boxes), and the launcher; fleet.yaml
// sets box: true and dependencies.yaml pins pin as fleetbox (none when
// empty). It returns the deployment repo and the out dir, built not yet.
func boxFleet(t *testing.T, boxes map[string]string, pin string) (fl, out string) {
	t.Helper()
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	box := func(name, def string) string {
		if b, ok := boxes[name]; ok {
			return b
		}
		return def
	}
	kernel := boxService(t, root, "kernel", 2, reg, []string{"beta"}, box("kernel", kernelBox), nil)
	gw := boxService(t, root, "gateway", 1, reg, nil, box("gateway", gatewayBox), map[string]string{
		"Dockerfile": gatewayDockerfile, "Cargo.toml": "[package]\nname = \"gateway\"\n",
		"webapp/package.json": "{}\n", "webapp/package-lock.json": "{}\n", "webapp/tacplus.yaml": "language: typescript\nsrc: proto\n",
	})
	echo := boxService(t, root, "echo", 101, reg, []string{"beta@0.1"}, box("echo", echoBox), nil)
	beta := boxService(t, root, "beta", 102, reg, nil, box("beta", betaBox), nil)
	launcherDir := filepath.Join(root, "launcher")
	write(t, filepath.Join(launcherDir, "go.mod"), "module github.com/tacplus-dev/launcher\n")
	write(t, filepath.Join(launcherDir, "main.go"), "package main\n")
	launcher := release(t, launcherDir, "v0.1.0")
	write(t, filepath.Join(reg, "registry.yaml"), "scope: global\nservices:\n    - {name: gateway, id: 1, contract: "+gw+"}\n    - {name: kernel, id: 2, contract: "+kernel+"}\n    - {name: echo, id: 101, contract: "+echo+"}\n    - {name: beta, id: 102, contract: "+beta+"}\n")
	fl = fleetRepo(t, root, reg, "  - {name: kernel, version: \"0.1\", repo: "+kernel+"}\n  - {name: gateway, version: \"0.1\", repo: "+gw+"}\n  - {name: echo, version: \"0.1\", repo: "+echo+"}\n  - {name: beta, version: \"0.1\", repo: "+beta+"}\n")
	b, _ := os.ReadFile(filepath.Join(fl, ManifestFile))
	write(t, filepath.Join(fl, ManifestFile), "box: true\n"+string(b)+"launcher: {version: \"0.1\", repo: "+launcher+"}\n")
	if pin != "" {
		write(t, filepath.Join(fl, "dependencies.yaml"), "tools:\n    go: \"1.25\"\nfleetbox: "+pin+"\n")
	}
	return fl, filepath.Join(root, "out")
}

// With box: true the fleet build writes the box's manifest from each
// service's box: section and the fleet's closure, and its box lock from the
// fleet's lock, and records both in fleet.lock.
func TestBuildWritesTheBoxManifestAndLock(t *testing.T) {
	fl, out := boxFleet(t, nil, testFleetbox)
	res, err := Build(fl, out)
	if err != nil {
		t.Fatal(err)
	}
	manifestData, err := os.ReadFile(filepath.Join(out, BoxDir, BoxManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	var m BoxManifest
	if err := yaml.Unmarshal(manifestData, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != 1 || m.Kernel != "kernel" || len(m.Services) != 4 {
		t.Fatalf("manifest = %+v", m)
	}
	byName := map[string]BoxService{}
	for _, s := range m.Services {
		byName[s.Name] = s
	}
	if k := byName["kernel"]; k.Binary != "/usr/bin/java" || len(k.DependsOn) != 0 || k.Readiness.TCP.Port != 5701 || k.Readiness.TimeoutSeconds != 180 || k.Config == nil {
		t.Fatalf("the kernel starts first, depending on nothing: %+v", k)
	}
	if e := byName["echo"]; strings.Join(e.DependsOn, ",") != "beta" || e.Config.Secrets != "echo" || e.Args[1] != "{secrets}" {
		t.Fatalf("echo's depends_on is its closure, beta (no floor): %+v", e)
	}
	if b := byName["beta"]; b.DependsOn != nil || b.StopTimeoutSeconds != 30 || b.Ports[0] != 9002 {
		t.Fatalf("beta = %+v", b)
	}
	if !strings.Contains(string(manifestData), "config: {}") {
		t.Fatalf("the kernel's empty config is written, so {config} renders:\n%s", manifestData)
	}

	lockData, err := os.ReadFile(filepath.Join(out, BoxDir, BoxLockFile))
	if err != nil {
		t.Fatal(err)
	}
	var bl BoxLock
	if err := yaml.Unmarshal(lockData, &bl); err != nil {
		t.Fatal(err)
	}
	if bl.Version != 1 || bl.Fleetbox != testFleetbox || bl.Gateway != GatewayService || len(bl.Services) != 4 {
		t.Fatalf("box lock = %+v", bl)
	}
	for i, s := range bl.Services {
		locked := res.Lock.Services[i]
		if s.Name != locked.Name || s.Image != locked.Image {
			t.Errorf("box lock service %d = %+v, want %s at its locked image %q", i, s, locked.Name, locked.Image)
		}
	}
	if gw := bl.Services[1]; gw.Image != "" || len(gw.Copy) != 2 || gw.Copy[1].To != "/opt/tacplus/webapp" {
		t.Fatalf("the gateway's copies are locked, its image is the fleet's own, added by tacplus fleet box: %+v", gw)
	}

	b := res.Lock.Box
	if b == nil || b.Fleetbox != testFleetbox || b.Manifest != sha256Hex(manifestData) || b.Lock != sha256Hex(lockData) || b.Image != "" {
		t.Fatalf("fleet.lock box = %+v", b)
	}
	if disk, _ := ReadLock(fl); disk.Box == nil || !reflect.DeepEqual(disk.Box, b) {
		t.Fatalf("fleet.lock on disk lacks the box: %+v", disk.Box)
	}
}

// The kernel and echo declare fleet-built in their next patch release.
func declaredBoxFleet(t *testing.T) (string, string, *Lock) {
	t.Helper()
	fl, out := boxFleet(t, nil, testFleetbox)
	m, err := ReadManifest(fl)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range m.Services {
		if s.Name != "echo" && s.Name != "kernel" {
			continue
		}
		dir := strings.TrimPrefix(s.Repo, "file://")
		config := filepath.Join(dir, "tacplus.yaml")
		registerFleetBuilt(t, m.Registries[0], s.Name)
		write(t, config, goldenRead(t, config)+"fleet-built: true\n")
		write(t, filepath.Join(dir, "Dockerfile"), "FROM base@"+mainDigest+"\n")
		release(t, dir, "v0.1.1")
	}
	manifest := filepath.Join(fl, ManifestFile)
	write(t, manifest, "images: release\n"+goldenRead(t, manifest))
	return fl, out, goldenBuild(t, fl, out)
}

func boxLockImages(t *testing.T, data string) map[string]string {
	t.Helper()
	var bl BoxLock
	if err := yaml.Unmarshal([]byte(data), &bl); err != nil {
		t.Fatal(err)
	}
	images := make(map[string]string, len(bl.Services))
	for _, s := range bl.Services {
		images[s.Name] = s.Image
	}
	return images
}

func TestBoxPackagesDeclaredFleetBuiltServices(t *testing.T) {
	fl, out, lock := declaredBoxFleet(t)
	incomplete := goldenRead(t, filepath.Join(out, BoxDir, BoxLockFile))
	if !strings.Contains(incomplete, "# The gateway's image is the one the fleet builds: tacplus fleet box adds it.\n"+
		"# Each fleet-built service's image is the one tacplus fleet images builds: tacplus fleet box adds it.\n") {
		t.Fatalf("box lock header:\n%s", incomplete)
	}
	want := map[string]string{"kernel": "", "echo": "", "gateway": ""}
	for _, s := range lock.Services {
		if s.Name == "beta" && boxImageRe.MatchString(s.Image) {
			want[s.Name] = s.Image
		}
	}
	if got := boxLockImages(t, incomplete); !maps.Equal(got, want) {
		t.Fatalf("incomplete box images = %v, want %v", got, want)
	}

	f := fakeServiceBuilds(t)
	built, err := Images(fl, out, ImagesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runStep = f.run
	gw, err := Gateway(fl, out, GatewayOptions{})
	if err != nil {
		t.Fatal(err)
	}

	const push = "example.org/fleet"
	want["gateway"] = push + "/gateway@" + gw.Image
	services := map[string]string{}
	for _, img := range built {
		services[img.Name] = push + "/" + img.Name + "@" + img.Image
	}
	if len(services) != 2 || services["kernel"] == "" || services["echo"] == "" {
		t.Fatalf("expected builds for kernel and echo, got %v", services)
	}
	for _, tc := range []struct {
		name      string
		overrides map[string]string
	}{
		{"default", nil},
		{"override", map[string]string{"echo": strings.Replace(services["echo"], push+"/echo", "mirror.example/pinned:echo", 1)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := &boxSteps{}
			runStep = steps.run
			if _, err := Box(fl, out, BoxOptions{Push: push, ServiceImages: tc.overrides}); err != nil {
				t.Fatal(err)
			}
			expectServices := maps.Clone(services)
			maps.Copy(expectServices, tc.overrides)
			expectBox := maps.Clone(want)
			maps.Copy(expectBox, expectServices)
			gen := steps.steps[0].Args
			completed := goldenRead(t, filepath.Join(gen[len(gen)-1], BoxLockFile))
			if got := boxLockImages(t, completed); !maps.Equal(got, expectBox) {
				t.Fatalf("completed box images = %v, want %v", got, expectBox)
			}
			locked, err := ReadLock(fl)
			if err != nil {
				t.Fatal(err)
			}
			if locked.Box == nil || !maps.Equal(locked.Box.ServiceImages, expectServices) || locked.Box.GatewayImage != want["gateway"] {
				t.Fatalf("fleet.lock box = %+v", locked.Box)
			}
		})
	}
	before := goldenRead(t, filepath.Join(fl, LockFile))
	goldenBuild(t, fl, out)
	if after := goldenRead(t, filepath.Join(fl, LockFile)); after != before {
		t.Fatalf("unchanged re-lock changed the built fleet:\n%s\nvs\n%s", before, after)
	}
}

func TestBoxRefusesInvalidFleetBuiltImages(t *testing.T) {
	fl, out, _ := declaredBoxFleet(t)
	withFakeBuilds(t, &fakeBuilds{}, "linux")
	if _, err := Gateway(fl, out, GatewayOptions{}); err != nil {
		t.Fatal(err)
	}
	const push = "example.org/fleet"
	if _, err := Box(fl, out, BoxOptions{Push: push}); err == nil || !strings.Contains(err.Error(), "run tacplus fleet images first") {
		t.Fatalf("Box before Images = %v", err)
	}
	fakeServiceBuilds(t)
	built, err := Images(fl, out, ImagesOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := ReadLock(fl)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		edit      func(*LockedImage)
		overrides map[string]string
		want      string
	}{
		{"commit", func(i *LockedImage) { i.Commit = strings.Repeat("0", 40) }, nil, "re-run tacplus fleet images"},
		{"version", func(i *LockedImage) { i.Version = "0.1.0" }, nil, "re-run tacplus fleet images"},
		{"platform", func(i *LockedImage) { i.Platform = "linux/amd64" }, nil, `box platform "linux/arm64"`},
		{"wrong digest", nil, map[string]string{"echo": "mirror.example/echo@" + mainDigest}, "not the echo image"},
		{"release service", nil, map[string]string{"beta": "mirror.example/beta@" + mainDigest}, "not a declared fleet-built service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lock.Built = slices.Clone(built)
			if tc.edit != nil {
				tc.edit(&lock.Built[0])
			}
			if err := writeBuildLocks(lock, fl, filepath.Join(out, "proto")); err != nil {
				t.Fatal(err)
			}
			if _, err := Box(fl, out, BoxOptions{Push: push, ServiceImages: tc.overrides}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// Without box: true nothing of a box is written or locked.
func TestBuildWithoutBoxWritesNoBox(t *testing.T) {
	fl, out := boxFleet(t, nil, "")
	m, _ := os.ReadFile(filepath.Join(fl, ManifestFile))
	write(t, filepath.Join(fl, ManifestFile), strings.TrimPrefix(string(m), "box: true\n"))
	res, err := Build(fl, out)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lock.Box != nil {
		t.Fatalf("box = %+v", res.Lock.Box)
	}
	if _, err := os.Stat(filepath.Join(out, BoxDir)); !os.IsNotExist(err) {
		t.Fatalf("%s/box written: %v", out, err)
	}
	if data, _ := os.ReadFile(filepath.Join(fl, LockFile)); strings.Contains(string(data), "box") {
		t.Fatalf("fleet.lock mentions a box:\n%s", data)
	}
}

func TestBuildRefusesABoxItCannotRun(t *testing.T) {
	for _, tc := range []struct {
		name  string
		boxes map[string]string
		pin   string
		want  string
	}{
		{"nopin", nil, "", "pin the fleetbox image"},
		{"tagpin", nil, "us-docker.pkg.dev/acme/tacplus/fleetbox:0.1.0", "by digest"},
		{"nobox", map[string]string{"beta": ""}, testFleetbox, `service "beta" has no box: section`},
		{"port", map[string]string{"beta": strings.Replace(betaBox, "9002", "9001", 1)}, testFleetbox, "port 9001 is also service echo's"},
		{"copies", map[string]string{"beta": strings.ReplaceAll(betaBox, "/opt/beta/beta", "/opt/echo")}, testFleetbox, "over /opt/echo/echo"},
		{"gatewayport", map[string]string{"gateway": strings.Replace(strings.Replace(gatewayBox, "  ports: [8443]\n", "", 1), "{http: {port: 8443, path: /healthz}}", "{tcp: {port: 1}}", 1)}, testFleetbox, "no port to expose"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fl, out := boxFleet(t, tc.boxes, tc.pin)
			if _, err := Build(fl, out); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// A box runs a kernel first and exposes a gateway; its services are copied
// from release images by digest, which a source-built fleet does not lock.
func TestBuildRefusesABoxWithoutItsKernelGatewayOrImages(t *testing.T) {
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	beta := boxService(t, root, "beta", 102, reg, nil, betaBox, nil)
	write(t, filepath.Join(reg, "registry.yaml"), "scope: global\nservices:\n    - {name: beta, id: 102, contract: "+beta+"}\n")
	fl := fleetRepo(t, root, reg, "  - {name: beta, version: \"0.1\", repo: "+beta+"}\n")
	b, _ := os.ReadFile(filepath.Join(fl, ManifestFile))
	write(t, filepath.Join(fl, ManifestFile), "box: true\n"+string(b))
	write(t, filepath.Join(fl, "dependencies.yaml"), "fleetbox: "+testFleetbox+"\n")
	if _, err := Build(fl, filepath.Join(root, "out")); err == nil || !strings.Contains(err.Error(), `runs no "kernel"`) {
		t.Fatalf("err = %v, want a box without a kernel refused", err)
	}

	fl, out := boxFleet(t, nil, testFleetbox)
	m, _ := os.ReadFile(filepath.Join(fl, ManifestFile))
	write(t, filepath.Join(fl, ManifestFile), "images: source\n"+string(m))
	if _, err := Build(fl, out); err == nil || !strings.Contains(err.Error(), "no release image by digest") {
		t.Fatalf("err = %v, want a source-built fleet's box refused", err)
	}
}

// boxSteps stands in for tacplus-image-build in tacplus fleet box: the
// fleetbox stage writes the context fleetbox image would, the box build
// pushes and records a digest derived from the context.
type boxSteps struct{ steps []Step }

func (f *boxSteps) run(s Step) error {
	f.steps = append(f.steps, s)
	output := ""
	for i, a := range s.Args {
		if a == "--output" {
			output = s.Args[i+1]
		}
	}
	ctx := s.Args[len(s.Args)-1]
	if dest, ok := strings.CutPrefix(output, "type=local,dest="); ok {
		manifest, err := os.ReadFile(filepath.Join(ctx, BoxManifestFile))
		if err != nil {
			return err
		}
		lock, err := os.ReadFile(filepath.Join(ctx, BoxLockFile))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dest, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dest, BoxManifestFile), manifest, 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, "Dockerfile"), []byte("FROM fleetbox\n# "+sha256Hex(lock)+"\n"), 0o644)
	}
	sum, err := treeDigest(ctx)
	if err != nil {
		return err
	}
	meta := ""
	for i, a := range s.Args {
		if a == "--metadata-file" {
			meta = s.Args[i+1]
		}
	}
	data, _ := json.Marshal(map[string]string{"containerimage.digest": "sha256:" + sum})
	return os.WriteFile(meta, data, 0o644)
}

// tacplus fleet box builds the box from fleet build's manifest and box lock,
// the gateway's image being the one tacplus fleet gateway built, and records
// the pushed image in fleet.lock; a re-lock that moves nothing keeps it.
func TestBoxBuildsPushesAndLocksTheImage(t *testing.T) {
	fl, out := boxFleet(t, nil, testFleetbox)
	if _, err := Build(fl, out); err != nil {
		t.Fatal(err)
	}
	withFakeBuilds(t, &fakeBuilds{}, "linux")
	if _, err := Box(fl, out, BoxOptions{Push: "us-docker.pkg.dev/acme/tacplus"}); err == nil || !strings.Contains(err.Error(), "tacplus fleet gateway") {
		t.Fatalf("err = %v, want the gateway built first", err)
	}
	gw, err := Gateway(fl, out, GatewayOptions{})
	if err != nil {
		t.Fatal(err)
	}

	f := &boxSteps{}
	runStep = f.run
	if _, err := Box(fl, out, BoxOptions{}); err == nil || !strings.Contains(err.Error(), "--push") {
		t.Fatalf("err = %v, want a registry to push to", err)
	}
	if _, err := Box(fl, out, BoxOptions{Push: "us-docker.pkg.dev/acme/tacplus", GatewayImage: "us-docker.pkg.dev/acme/tacplus/gateway@sha256:" + strings.Repeat("0", 64)}); err == nil || !strings.Contains(err.Error(), "not the gateway image") {
		t.Fatalf("err = %v, want a gateway image other than the locked one refused", err)
	}
	b, err := Box(fl, out, BoxOptions{Push: "us-docker.pkg.dev/acme/tacplus"})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.steps) != 2 {
		t.Fatalf("steps = %+v", f.steps)
	}
	// The pinned fleetbox writes the box's context from the completed lock.
	gen := f.steps[0]
	dockerfile, _ := os.ReadFile(filepath.Join(gen.Args[len(gen.Args)-1], "Dockerfile"))
	if !strings.Contains(string(dockerfile), "FROM "+testFleetbox) || !strings.Contains(string(dockerfile), `"/usr/local/bin/fleetbox", "image"`) {
		t.Fatalf("fleetbox stage Dockerfile:\n%s", dockerfile)
	}
	completed, _ := os.ReadFile(filepath.Join(gen.Args[len(gen.Args)-1], BoxLockFile))
	wantGateway := "us-docker.pkg.dev/acme/tacplus/gateway@" + gw.Image
	if !strings.Contains(string(completed), "image: "+wantGateway) {
		t.Fatalf("the box lock fleetbox reads carries the gateway's image %s:\n%s", wantGateway, completed)
	}
	push := strings.Join(f.steps[1].Args, " ")
	if !strings.Contains(push, "--platform linux/arm64") || !strings.Contains(push, "name=us-docker.pkg.dev/acme/tacplus/box:") || !strings.Contains(push, "push=true") {
		t.Fatalf("box build = %s", push)
	}
	if b.Platform != "linux/arm64" || b.GatewayImage != wantGateway || !strings.HasPrefix(b.Image, "us-docker.pkg.dev/acme/tacplus/box:") || !buildImageRe.MatchString(b.Image) {
		t.Fatalf("box = %+v", b)
	}
	locked, _ := ReadLock(fl)
	if locked.Box == nil || !reflect.DeepEqual(locked.Box, b) || locked.Gateway == nil {
		t.Fatalf("fleet.lock box = %+v", locked.Box)
	}
	merged, _ := os.ReadFile(filepath.Join(out, "proto", LockFile))
	built, _ := os.ReadFile(filepath.Join(fl, LockFile))
	if string(merged) != string(built) {
		t.Fatal("the merged tree's fleet.lock is not the deployment repo's")
	}

	if _, err := Build(fl, out); err != nil {
		t.Fatal(err)
	}
	if relocked, _ := os.ReadFile(filepath.Join(fl, LockFile)); string(relocked) != string(built) {
		t.Fatalf("a re-lock that moves nothing keeps the box:\n%s\nvs\n%s", built, relocked)
	}

	// A re-lock of the same inputs from an older tacplus adds metadata
	// while keeping the gateway and box images it already built.
	for i := range locked.Services {
		s := &locked.Services[i]
		s.ImageFrom, s.FleetBuiltBy, s.FleetBuilt = "", "", false
	}
	if err := writeLock(locked, filepath.Join(fl, LockFile)); err != nil {
		t.Fatal(err)
	}
	res, err := Build(fl, out)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lock.Box == nil || !reflect.DeepEqual(res.Lock.Box, b) || res.Lock.Gateway == nil || res.Lock.Gateway.Image != gw.Image {
		t.Fatalf("re-locking an old lock lost its built images: box %+v, gateway %+v", res.Lock.Box, res.Lock.Gateway)
	}

	// A box from another build of the fleet is refused.
	write(t, filepath.Join(out, BoxDir, BoxManifestFile), "version: 1\n")
	if _, err := Box(fl, out, BoxOptions{Push: "us-docker.pkg.dev/acme/tacplus"}); err == nil || !strings.Contains(err.Error(), "run tacplus fleet build") {
		t.Fatalf("err = %v, want a stale box refused", err)
	}
}

func TestBoxRefusesAFleetWithoutABox(t *testing.T) {
	fl, out := gatewayFleet(t, "  webapp: {dir: web, title: Echo}\n", echoWebapp)
	if _, err := Box(fl, out, BoxOptions{Push: "r.example/x"}); err == nil || !strings.Contains(err.Error(), "box: true") {
		t.Fatalf("err = %v", err)
	}
}

// The checks across services: a dependency the box does not run, a cycle, a
// copy over another service's.
func TestCheckBox(t *testing.T) {
	img := "r.example/x@sha256:" + strings.Repeat("a", 64)
	box := func() (*BoxManifest, *BoxLock) {
		return &BoxManifest{Version: 1, Kernel: "kernel", Services: []BoxService{
			{Name: "kernel", Binary: "/usr/bin/java"},
			{Name: "gateway", Binary: "/opt/gateway/gateway", Ports: []int{8443}},
			{Name: "a", Binary: "/opt/a/a", DependsOn: []string{"b"}},
			{Name: "b", Binary: "/opt/b/b"},
		}}, &BoxLock{Version: 1, Fleetbox: img, Gateway: "gateway", Services: []BoxLockService{
			{Name: "kernel", Image: img, Copy: []tacplusyaml.BoxCopy{{From: "/k.jar", To: "/opt/kernel/k.jar"}}},
			{Name: "gateway", Copy: []tacplusyaml.BoxCopy{{From: "/g", To: "/opt/gateway/gateway"}}},
			{Name: "a", Image: img, Copy: []tacplusyaml.BoxCopy{{From: "/a", To: "/opt/a/a"}}},
			{Name: "b", Image: img, Copy: []tacplusyaml.BoxCopy{{From: "/b", To: "/opt/b/b"}}},
		}}
	}
	m, bl := box()
	if err := checkBox(m, bl, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkBox(m, bl, true, nil); err == nil || !strings.Contains(err.Error(), `service "gateway": image ""`) {
		t.Fatalf("err = %v, want a complete lock to carry the gateway's image", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*BoxManifest, *BoxLock)
		want string
	}{
		{"unknown", func(m *BoxManifest, _ *BoxLock) { m.Services[2].DependsOn = []string{"c"} }, `depends on "c"`},
		{"cycle", func(m *BoxManifest, _ *BoxLock) { m.Services[3].DependsOn = []string{"a"} }, "cycle among a, b"},
		{"overlap", func(_ *BoxManifest, bl *BoxLock) { bl.Services[3].Copy[0].To = "/opt/a" }, "over /opt/a/a of service a"},
		{"reserved", func(_ *BoxManifest, bl *BoxLock) { bl.Services[3].Copy[0].To = "/usr/bin" }, "over /usr/bin/java"},
		{"pin", func(_ *BoxManifest, bl *BoxLock) { bl.Fleetbox = "fleetbox:latest" }, "not by digest"},
	} {
		m, bl := box()
		tc.edit(m, bl)
		if err := checkBox(m, bl, false, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}
