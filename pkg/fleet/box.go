// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.uber.org/zap"
	"gopkg.in/yaml.v3"

	"github.com/tacplus-dev/tacplus/pkg/tacplusyaml"
)

// A fleet's box is the fleetbox image that runs every one of its services in
// one container (tacplus-dev/roadmap decisions/fleetbox-2026-11-22.md; #951,
// decided 2026-11-28). fleet.yaml's box: true turns it on, and it is split as
// the gateway image is:
//
//   - tacplus fleet build writes the box's manifest and box lock (fleetbox's
//     docs/USER.md, The manifest and The box lock, version 1) under
//     <out>/box, from each service's box: section read at its locked commit
//     (tacplusyaml.Box), the fleet's closure (depends_on) and its lock (each
//     release image by digest), checks them by fleetbox's rules, and records
//     both by digest in fleet.lock, with the fleetbox image dependencies.yaml
//     pins. It needs no container runtime.
//   - tacplus fleet box --push <registry> builds the box from them: the
//     gateway's image is the one tacplus fleet gateway built, a declared
//     fleet-built service's the one tacplus fleet images built, the pinned
//     fleetbox writes the box's Dockerfile (fleetbox image), and the box is
//     built with tacplus-image-build, pushed, and recorded by digest.

// The box's files under tacplus fleet build's output directory.
const (
	BoxDir          = "box"
	BoxManifestFile = "manifest.yaml"
	BoxLockFile     = "box.lock"
	// boxVersion is the manifest and box lock version this writes.
	boxVersion = 1
	// KernelService is the registry name of a fleet's kernel, which the box
	// starts first.
	KernelService = "kernel"
	// boxPinKey is dependencies.yaml's pin of the fleetbox image.
	boxPinKey = "fleetbox"
)

// LockedBox is fleet.lock's box: section. tacplus fleet build writes the
// fleetbox image and the sha256 of the manifest and box lock it wrote;
// tacplus fleet box adds the platform, the fleet-built images it took and the
// box's image, pushed, by digest.
type LockedBox struct {
	Fleetbox      string            `yaml:"fleetbox"`
	Manifest      string            `yaml:"manifest"`
	Lock          string            `yaml:"lock"`
	Platform      string            `yaml:"platform,omitempty"`
	GatewayImage  string            `yaml:"gateway_image,omitempty"`
	ServiceImages map[string]string `yaml:"service_images,omitempty"`
	Image         string            `yaml:"image,omitempty"`
}

// unbuilt is the box as tacplus fleet build writes it.
func (b LockedBox) unbuilt() LockedBox {
	return LockedBox{Fleetbox: b.Fleetbox, Manifest: b.Manifest, Lock: b.Lock}
}

// BoxManifest is fleetbox's manifest, version 1.
type BoxManifest struct {
	Version  int          `yaml:"version"`
	Kernel   string       `yaml:"kernel"`
	Services []BoxService `yaml:"services"`
}

// BoxService is one service of the manifest: its box: section, and its
// dependencies from the fleet.
type BoxService struct {
	Name               string                    `yaml:"name"`
	Binary             string                    `yaml:"binary"`
	Args               []string                  `yaml:"args,omitempty"`
	Env                map[string]string         `yaml:"env,omitempty"`
	Ports              []int                     `yaml:"ports,omitempty"`
	Readiness          *tacplusyaml.BoxReadiness `yaml:"readiness,omitempty"`
	DependsOn          []string                  `yaml:"depends_on,omitempty"`
	Config             *tacplusyaml.BoxConfig    `yaml:"config,omitempty"`
	StopTimeoutSeconds int                       `yaml:"stop_timeout_seconds,omitempty"`
}

// BoxLock is fleetbox's box lock, version 1.
type BoxLock struct {
	Version  int              `yaml:"version"`
	Fleetbox string           `yaml:"fleetbox"`
	Gateway  string           `yaml:"gateway"`
	Services []BoxLockService `yaml:"services"`
}

// BoxLockService is a service's image and what the box copies from it.
// tacplus fleet box fills in the images built by fleet gateway and fleet images.
type BoxLockService struct {
	Name  string                `yaml:"name"`
	Image string                `yaml:"image,omitempty"`
	Copy  []tacplusyaml.BoxCopy `yaml:"copy"`
}

// boxImageRe is an image fleetbox takes: <name>[:tag]@sha256:<64 hex>.
var boxImageRe = regexp.MustCompile(`^[A-Za-z0-9._/:-]+@sha256:[0-9a-f]{64}$`)

// boxPin reads the fleetbox image dependencies.yaml pins.
func boxPin(pins string) (string, error) {
	data, err := os.ReadFile(pins)
	if err != nil {
		return "", err
	}
	var f map[string]any
	if err := yaml.Unmarshal(data, &f); err != nil {
		return "", fmt.Errorf("fleet: parsing %s: %w", pins, err)
	}
	pin, _ := f[boxPinKey].(string)
	if pin == "" {
		return "", fmt.Errorf("fleet: %s sets box: true: pin the fleetbox image the box is built on in dependencies.yaml, %s: <image>@sha256:<digest>", ManifestFile, boxPinKey)
	}
	if !boxImageRe.MatchString(pin) {
		return "", fmt.Errorf("fleet: dependencies.yaml: %s %q must name the image by digest, <name>[:tag]@sha256:<64 hex>", boxPinKey, pin)
	}
	return pin, nil
}

// writeBox writes the box's manifest and box lock under outDir/box, from
// each service's box: section (boxes, by name), its depends and its locked
// image, checks them, and returns the lock's box: section.
func writeBox(pins, outDir string, lock *Lock, boxes map[string]*tacplusyaml.Box) (*LockedBox, error) {
	pin, err := boxPin(pins)
	if err != nil {
		return nil, err
	}
	runs := map[string]bool{}
	for _, s := range lock.Services {
		runs[s.Name] = true
	}
	for _, need := range []struct{ name, why string }{
		{KernelService, "the box starts it first"},
		{GatewayService, "the box exposes its ports alone"},
	} {
		if !runs[need.name] {
			return nil, fmt.Errorf("fleet: %s sets box: true, but the fleet runs no %q: %s", ManifestFile, need.name, need.why)
		}
	}
	m := &BoxManifest{Version: boxVersion, Kernel: KernelService}
	bl := &BoxLock{Version: boxVersion, Fleetbox: pin, Gateway: GatewayService}
	declared := map[string]bool{}
	for _, s := range lock.Services {
		b := boxes[s.Name]
		if b == nil {
			return nil, fmt.Errorf("fleet: %s sets box: true, but service %q has no box: section in its %s at %s: declare how it runs in the box (docs/USER.md, The fleet's box)", ManifestFile, s.Name, tacplusyaml.Filename, s.Version)
		}
		image := s.Image
		if s.FleetBuiltBy == FleetBuiltByDeclared {
			declared[s.Name] = true
		}
		if s.Name == GatewayService || declared[s.Name] {
			image = ""
		} else if !boxImageRe.MatchString(image) {
			return nil, fmt.Errorf("fleet: %s sets box: true, but service %q has no release image by digest (images: source locks none): the box copies each service from its release image", ManifestFile, s.Name)
		}
		var depends []string
		// The box starts the kernel first and makes every other service
		// depend on it, so the kernel's own depends are not the box's.
		if s.Name != KernelService {
			for _, d := range s.Depends {
				name, _ := tacplusyaml.SplitDepend(d)
				if !contains(depends, name) {
					depends = append(depends, name)
				}
			}
		}
		m.Services = append(m.Services, BoxService{
			Name: s.Name, Binary: b.Binary, Args: b.Args, Env: b.Env, Ports: b.Ports, Readiness: b.Readiness,
			DependsOn: depends, Config: b.Config, StopTimeoutSeconds: b.StopTimeoutSeconds,
		})
		bl.Services = append(bl.Services, BoxLockService{Name: s.Name, Image: image, Copy: b.Copy})
	}
	if err := checkBox(m, bl, false, declared); err != nil {
		return nil, err
	}
	manifestData, err := marshalBox(m, "# The fleet's box manifest (fleetbox docs/USER.md, The manifest). Written by tacplus fleet build; regenerate, do not edit.\n")
	if err != nil {
		return nil, err
	}
	header := "# The fleet's box lock (fleetbox docs/USER.md, The box lock). Written by tacplus fleet build; regenerate, do not edit.\n" +
		"# The gateway's image is the one the fleet builds: tacplus fleet box adds it.\n"
	if len(declared) > 0 {
		header += "# Each fleet-built service's image is the one tacplus fleet images builds: tacplus fleet box adds it.\n"
	}
	lockData, err := marshalBox(bl, header)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(outDir, BoxDir)
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	for name, data := range map[string][]byte{BoxManifestFile: manifestData, BoxLockFile: lockData} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return nil, fmt.Errorf("fleet: writing the box's %s: %w", name, err)
		}
	}
	return &LockedBox{Fleetbox: pin, Manifest: sha256Hex(manifestData), Lock: sha256Hex(lockData)}, nil
}

// checkBox checks the manifest and box lock together by fleetbox's rules
// that span services (each service's own are tacplusyaml.CheckBox's): ports
// and copies unshared, the kernel depending on nothing, every dependency in
// the box and no cycle, every image by digest (fleet-built images may be
// empty until complete) and a gateway with a port to expose.
func checkBox(m *BoxManifest, bl *BoxLock, complete bool, declared map[string]bool) error {
	if !boxImageRe.MatchString(bl.Fleetbox) {
		return fmt.Errorf("fleet: the box's fleetbox image %q is not by digest", bl.Fleetbox)
	}
	names := map[string]bool{}
	ports := map[int]string{}
	for _, s := range m.Services {
		names[s.Name] = true
		for _, p := range s.Ports {
			if other, ok := ports[p]; ok {
				return fmt.Errorf("fleet: the box: service %q: port %d is also service %s's, and they share one container", s.Name, p, other)
			}
			ports[p] = s.Name
		}
	}
	for _, s := range m.Services {
		for _, d := range s.DependsOn {
			if !names[d] || d == s.Name {
				return fmt.Errorf("fleet: the box: service %q depends on %q, which is not another service of the box", s.Name, d)
			}
		}
	}
	// A start order exists: the kernel first, each service after its
	// dependencies (fleetbox refuses a cycle).
	done := map[string]bool{}
	for progress := true; progress && len(done) < len(m.Services); {
		progress = false
		for _, s := range m.Services {
			if done[s.Name] || (s.Name != m.Kernel && !done[m.Kernel]) {
				continue
			}
			ready := true
			for _, d := range s.DependsOn {
				ready = ready && done[d]
			}
			if ready {
				done[s.Name], progress = true, true
			}
		}
	}
	if len(done) < len(m.Services) {
		var left []string
		for _, s := range m.Services {
			if !done[s.Name] {
				left = append(left, s.Name)
			}
		}
		return fmt.Errorf("fleet: the box: a dependency cycle among %s", strings.Join(left, ", "))
	}
	var gateway *BoxService
	for i := range m.Services {
		if m.Services[i].Name == bl.Gateway {
			gateway = &m.Services[i]
		}
	}
	if gateway == nil || len(gateway.Ports) == 0 {
		return fmt.Errorf("fleet: the box: the gateway, %q, has no port to expose: list its ports in its box: section", bl.Gateway)
	}
	type target struct{ path, owner string }
	var targets []target
	for _, r := range tacplusyaml.BoxReserved {
		targets = append(targets, target{r, "the fleetbox image's"})
	}
	for _, s := range bl.Services {
		pending := !complete && s.Image == "" && (s.Name == bl.Gateway || declared[s.Name])
		if !pending && !boxImageRe.MatchString(s.Image) {
			return fmt.Errorf("fleet: the box: service %q: image %q is not by digest", s.Name, s.Image)
		}
		for _, c := range s.Copy {
			for _, t := range targets {
				if tacplusyaml.BoxWithin(t.path, c.To) || tacplusyaml.BoxWithin(c.To, t.path) {
					return fmt.Errorf("fleet: the box: service %q copies to %s, over %s of %s", s.Name, c.To, t.path, t.owner)
				}
			}
			targets = append(targets, target{c.To, "service " + s.Name})
		}
	}
	return nil
}

// marshalBox is v as YAML, after header.
func marshalBox(v any, header string) ([]byte, error) {
	data, err := yaml.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append([]byte(header), data...), nil
}

// sha256Hex is the sha256 of data, in hex.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// BoxOptions are tacplus fleet box's flags.
type BoxOptions struct {
	// Push is the registry the box is pushed to, as <Push>/box.
	Push string
	// GatewayImage is where the gateway image tacplus fleet gateway built
	// was pushed, by digest; <Push>/gateway@<its digest> by default.
	GatewayImage string
	// ServiceImages overrides <Push>/<name>@<built digest> for declared services.
	ServiceImages map[string]string
}

// imageRef names the pushed image at exactly the digest the fleet built.
func (opts BoxOptions) imageRef(name, digest string) (string, error) {
	ref, overridden := opts.ServiceImages[name]
	if name == GatewayService {
		ref, overridden = opts.GatewayImage, opts.GatewayImage != ""
	}
	if !overridden {
		ref = opts.Push + "/" + name + "@" + digest
	}
	if !boxImageRe.MatchString(ref) || !strings.HasSuffix(ref, "@"+digest) {
		return "", fmt.Errorf("fleet: %s is not the %s image %s locks, %s, by digest", ref, name, LockFile, digest)
	}
	return ref, nil
}

// serviceImageRefs resolves exactly the declared services against their locked builds.
func (opts BoxOptions) serviceImageRefs(lock *Lock, platform string) (map[string]string, error) {
	built := make(map[string]LockedImage, len(lock.Built))
	for _, img := range lock.Built {
		built[img.Name] = img
	}
	var refs map[string]string
	for _, s := range lock.Services {
		if s.FleetBuiltBy != FleetBuiltByDeclared {
			continue
		}
		img, ok := built[s.Name]
		if !ok {
			return nil, fmt.Errorf("fleet: service %q has no built image in %s: run tacplus fleet images first", s.Name, LockFile)
		}
		if img.Commit != s.Commit || img.Version != s.Version {
			return nil, fmt.Errorf("fleet: service %q has a stale built image (%s at %s), expected %s at %s: re-run tacplus fleet images", s.Name, img.Version, img.Commit, s.Version, s.Commit)
		}
		if img.Platform != platform {
			return nil, fmt.Errorf("fleet: service %q image platform %q differs from the box platform %q: re-run tacplus fleet images --platform %s", s.Name, img.Platform, platform, platform)
		}
		ref, err := opts.imageRef(s.Name, img.Image)
		if err != nil {
			return nil, err
		}
		if refs == nil {
			refs = make(map[string]string)
		}
		refs[s.Name] = ref
	}
	for name := range opts.ServiceImages {
		if _, ok := refs[name]; !ok {
			return nil, fmt.Errorf("fleet: --service-image %q is not a declared fleet-built service", name)
		}
	}
	return refs, nil
}

// pushRe is a registry and repository path, with no tag or digest.
var pushRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(:[0-9]+)?(/[a-z0-9][a-z0-9._-]*)*$`)

// boxGenDockerfile runs the pinned fleetbox's image command over the box's
// manifest and completed lock: its output, the box's build context, is the
// build's only result.
const boxGenDockerfile = `# Written by tacplus fleet box: the pinned fleetbox writes the box's build context.
FROM %s AS image
COPY manifest.yaml box.lock /in/
RUN ["/usr/local/bin/fleetbox", "image", "--lock", "/in/box.lock", "--manifest", "/in/manifest.yaml", "--out", "/tmp/box"]
FROM scratch
COPY --from=image /tmp/box /
`

// Box builds the box from the manifest and box lock under outDir/box and the
// fleet's built images. It pushes the result to opts.Push and records the image
// in fleet.lock's box: section in the deployment repo and merged tree.
func Box(manifestDir, outDir string, opts BoxOptions) (*LockedBox, error) {
	lock, err := ReadLock(manifestDir)
	if err != nil {
		return nil, fmt.Errorf("fleet: %w; run tacplus fleet build first", err)
	}
	if lock.Box == nil {
		return nil, fmt.Errorf("fleet: %s has no box: section: set box: true in %s and run tacplus fleet build", LockFile, ManifestFile)
	}
	if opts.Push == "" || !pushRe.MatchString(opts.Push) {
		return nil, fmt.Errorf("fleet: name the registry the box is pushed to, --push <registry>/<path> with no tag (got %q)", opts.Push)
	}
	out, err := filepath.Abs(outDir)
	if err != nil {
		return nil, err
	}
	boxDir, protoDir := filepath.Join(out, BoxDir), filepath.Join(out, "proto")
	mine, err := os.ReadFile(filepath.Join(manifestDir, LockFile))
	if err != nil {
		return nil, err
	}
	if theirs, err := os.ReadFile(filepath.Join(protoDir, LockFile)); err != nil || !bytes.Equal(mine, theirs) {
		return nil, fmt.Errorf("fleet: %s is not the merged tree of %s: run tacplus fleet build (--out %s) first", protoDir, filepath.Join(manifestDir, LockFile), outDir)
	}
	manifestData, err := os.ReadFile(filepath.Join(boxDir, BoxManifestFile))
	if err != nil {
		return nil, fmt.Errorf("fleet: %w: run tacplus fleet build (--out %s) first", err, outDir)
	}
	lockData, err := os.ReadFile(filepath.Join(boxDir, BoxLockFile))
	if err != nil {
		return nil, fmt.Errorf("fleet: %w: run tacplus fleet build (--out %s) first", err, outDir)
	}
	if sha256Hex(manifestData) != lock.Box.Manifest || sha256Hex(lockData) != lock.Box.Lock {
		return nil, fmt.Errorf("fleet: %s is not the box of %s: run tacplus fleet build (--out %s) first", boxDir, filepath.Join(manifestDir, LockFile), outDir)
	}
	if hostOS != "linux" {
		return nil, fmt.Errorf("fleet: the box builds on Linux, in the build image (on %s)", hostOS)
	}
	platform := "linux/" + hostArch
	serviceImages, err := opts.serviceImageRefs(lock, platform)
	if err != nil {
		return nil, err
	}
	if lock.Gateway == nil {
		return nil, fmt.Errorf("fleet: %s has no gateway: section: run tacplus fleet gateway first, whose image the box copies the gateway from", LockFile)
	}
	gatewayImage, err := opts.imageRef(GatewayService, lock.Gateway.Image)
	if err != nil {
		return nil, err
	}

	var m BoxManifest
	if err := strictYAML(manifestData, &m); err != nil {
		return nil, fmt.Errorf("fleet: %s: %w", filepath.Join(boxDir, BoxManifestFile), err)
	}
	var bl BoxLock
	if err := strictYAML(lockData, &bl); err != nil {
		return nil, fmt.Errorf("fleet: %s: %w", filepath.Join(boxDir, BoxLockFile), err)
	}
	for i := range bl.Services {
		if bl.Services[i].Name == bl.Gateway {
			bl.Services[i].Image = gatewayImage
		} else if ref, ok := serviceImages[bl.Services[i].Name]; ok {
			bl.Services[i].Image = ref
		}
	}
	if err := checkBox(&m, &bl, true, nil); err != nil {
		return nil, err
	}
	completed, err := marshalBox(&bl, "# The fleet's box lock, with the gateway's image: written by tacplus fleet box.\n")
	if err != nil {
		return nil, err
	}

	// The pinned fleetbox writes the box's build context.
	gen, ctx := filepath.Join(boxDir, "image"), filepath.Join(boxDir, "context")
	for _, d := range []string{gen, ctx} {
		if err := os.RemoveAll(d); err != nil {
			return nil, err
		}
	}
	if err := os.MkdirAll(gen, 0o755); err != nil {
		return nil, err
	}
	for name, data := range map[string][]byte{
		BoxManifestFile: manifestData, BoxLockFile: completed,
		"Dockerfile": fmt.Appendf(nil, boxGenDockerfile, bl.Fleetbox),
	} {
		if err := os.WriteFile(filepath.Join(gen, name), data, 0o644); err != nil {
			return nil, err
		}
	}
	epoch := "SOURCE_DATE_EPOCH=0"
	if err := runStep(Step{Dir: boxDir, Env: []string{epoch}, Args: []string{"tacplus-image-build",
		"--output", "type=local,dest=" + ctx, gen}}); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(ctx, "Dockerfile")); err != nil {
		return nil, fmt.Errorf("fleet: fleetbox image wrote no Dockerfile: %w", err)
	}

	// The box, pushed.
	name := opts.Push + "/box:box-" + sha256Hex(append(append([]byte{}, completed...), manifestData...))[:12]
	meta := filepath.Join(boxDir, "image.json")
	if err := runStep(Step{Dir: boxDir, Env: []string{epoch}, Args: []string{"tacplus-image-build",
		"--platform", platform,
		"--output", "type=image,name=" + name + ",push=true,rewrite-timestamp=true",
		"--metadata-file", meta, ctx}}); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(meta)
	if err != nil {
		return nil, err
	}
	var md map[string]any
	if err := json.Unmarshal(data, &md); err != nil {
		return nil, fmt.Errorf("fleet: %s: %w", meta, err)
	}
	digest, _ := md["containerimage.digest"].(string)
	if !strings.HasPrefix(digest, "sha256:") {
		return nil, fmt.Errorf("fleet: %s records no image digest", meta)
	}
	lock.Box.Platform, lock.Box.GatewayImage, lock.Box.Image = platform, gatewayImage, name+"@"+digest
	lock.Box.ServiceImages = serviceImages
	if err := writeBuildLocks(lock, manifestDir, protoDir); err != nil {
		return nil, err
	}
	zap.L().Info("fleet box built", zap.String("image", lock.Box.Image))
	return lock.Box, nil
}

// strictYAML decodes data into v, refusing a field v does not have, as
// fleetbox does.
func strictYAML(data []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	return dec.Decode(v)
}
