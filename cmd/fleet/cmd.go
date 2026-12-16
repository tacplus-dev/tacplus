// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/tacplus-dev/tacplus/pkg/fleet"
)

var (
	manifestDir string
	outDir      string
	check       bool
)

var rootCmd = &cobra.Command{
	Use:   "fleet",
	Short: "Build a fleet from a deployment repo's fleet.yaml",
}

var buildCmd = &cobra.Command{
	Use:   "build",
	Short: "Resolve, check and merge every service the fleet runs; write fleet.lock",
	Long: `Read fleet.yaml in the deployment repo: the registries the fleet trusts,
the tacplus floor, and every service it runs with the repo implementing it and
the release line it runs. Resolve each service's line (version: MAJOR.MINOR) to
its highest released vMAJOR.MINOR.PATCH tag, pre-releases excluded unless named
(version: MAJOR.MINOR.PATCH-pre), and to the image that release published,
unless the fleet builds the service's image (the gateway; a service declaring
fleet-built: true; every service under images: source).
Check each against the registries (same id, contract name declared) and against
the others (every declared dependency runs in the fleet at a satisfying
version), merge the protos into <out>/proto with the deployment repo's own
dependencies.yaml as the pins, run the whole-fleet checks, and write fleet.lock:
each service's exact version, commit and release image digest when one is used.
image_from records release or fleet. For a fleet image, fleet_built_by gives
the reason (gateway, images-source or fleet-built). fleet_built records the
service's fleet-built: true declaration at its locked commit.

With box: true in fleet.yaml it also writes the fleet's box manifest and box
lock under <out>/box (fleetbox's formats), from each service's box: section at
its locked commit, the fleet's closure and the lock, checks them, and records
them in fleet.lock; tacplus fleet box builds the box from them.

A service releases.yaml (beside fleet.yaml) names is locked at that main
release, at the 40-hex commit it gives. When the fleet uses its release image,
the lock takes the digest from releases.yaml. The lock records the version as
main-<12 hex> and pinned: true. In release mode, generation_inputs checks
contract fingerprints for pinned images. For a normal tag, tagged_releases
supplies the same evidence without changing tag selection.

Re-running it re-locks: a new patch of a stated line is taken; a new minor is a
fleet.yaml change. --check changes nothing: it lists, per service, a newer patch
(which re-locking takes) and a newer minor, or that it is pinned at a main
release, and fails when a service would move on re-lock. Its image column shows
the source and reason from fleet.lock, or - for a lock without image_from.

The merged tree is what the fleet-side services (the state host, the gateway,
the operator) are generated from: tacplus build --src <out>/proto.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if check {
			return runCheck()
		}
		res, err := fleet.Build(manifestDir, outDir)
		if err != nil {
			return err
		}
		fmt.Printf("fleet: %d services resolved; merged protos in %s; lock written\n", len(res.Lock.Services), res.ProtoDir)
		for _, s := range res.Lock.Services {
			fmt.Printf("  %-20s id %-5d %-12s image %-28s %s @ %s\n", s.Name, s.ID, s.Version, s.ImageColumn(), s.Repo, short(s.Commit))
		}
		return nil
	},
}

// runCheck prints what is newer than fleet.lock and fails when re-locking
// would change it.
func runCheck() error {
	report, err := fleet.Check(manifestDir)
	if err != nil {
		return err
	}
	stale := 0
	for _, a := range report {
		locked := a.Locked
		if locked == "" {
			locked = "(not locked)"
		}
		var notes []string
		if a.Pinned != "" {
			notes = append(notes, "pinned "+a.Pinned+" ("+fleet.ReleasesFile+")")
		}
		if a.Patch != "" {
			notes = append(notes, "newer patch "+a.Patch)
		}
		if a.Minor != "" {
			notes = append(notes, "newer minor "+a.Minor)
		}
		if a.TagMismatch {
			notes = append(notes, "tagged release record differs from lock")
		}
		if a.Pinned != "" && a.Stale() {
			notes = append(notes, "not locked there")
		}
		if len(notes) == 0 {
			notes = append(notes, "up to date")
		}
		if a.Stale() {
			stale++
		}
		fmt.Printf("  %-20s %-12s locked %-12s image %-28s %s\n", a.Name, a.Version, locked, a.ImageColumn(), strings.Join(notes, ", "))
	}
	if stale > 0 {
		return fmt.Errorf("fleet: %d of %d services would move on re-lock; run tacplus fleet build and commit %s", stale, len(report), fleet.LockFile)
	}
	return nil
}

var (
	clientsOnly bool
	prebuilt    string
	platform    string
)

var gatewayCmd = &cobra.Command{
	Use:   "gateway",
	Short: "Build the fleet's gateway image, with the merged webapp and clients, from fleet.lock",
	Long: `Read fleet.lock (never re-resolving) and build the fleet's gateway image:
at the locked gateway release, the gateway generated against the merged protos
tacplus fleet build wrote under <out>/proto, its own webapp at /, every module
a service contributes at /-/apps/<service>/ with their index /-/apps.json, every
contributed client at /-/clients/<service>/<client>/<os>/<arch>, and the
launcher. Each part is built by its fixed recipe at its locked commit, the
image by tacplus-image-build at the gateway commit's time with rewritten
timestamps, into <out>/gateway/image.tar (an OCI layout); nothing is pushed.
It runs in the build image, named by digest in TACPLUS_BUILD_IMAGE, and
writes fleet.lock's gateway: section: every input and output by digest.

--platform builds the image for linux/amd64 or linux/arm64 (default: this
machine's): another platform's gateway and launcher are cross-compiled, and
the Dockerfile's RUN steps run under BuildKit's QEMU emulation.

--check rebuilds and fails when any digest differs from the lock's, changing
nothing: building twice gives the same image.

The darwin/arm64 builds of rust: and swift: clients are the macos runner's:
there, --clients-only builds them into <out>/gateway/clients; pass that
directory to the Linux build as --prebuilt.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		g, err := fleet.Gateway(manifestDir, outDir, fleet.GatewayOptions{Check: check, ClientsOnly: clientsOnly, Prebuilt: prebuilt, Platform: platform})
		if err != nil {
			return err
		}
		switch {
		case clientsOnly:
			fmt.Printf("fleet: this host's clients built in %s/gateway/clients\n", outDir)
		case check:
			fmt.Printf("fleet: the gateway rebuilt to the locked digests; image %s\n", g.Image)
		default:
			fmt.Printf("fleet: gateway %s image %s in %s/gateway/image.tar; lock written\n", g.Version, g.Image, outDir)
		}
		return nil
	},
}

var imagesCmd = &cobra.Command{
	Use:   "images",
	Short: "Build declared fleet-built service images from fleet.lock",
	Long: `Build each service that fleet.lock records as fleet_built_by: fleet-built
under images: release. At its locked commit, generate the service against
<out>/proto, run its Go, Rust or Java recipe, and build its Dockerfile for
linux/amd64 or linux/arm64. The build image is named by digest in
TACPLUS_BUILD_IMAGE.

Each OCI image lands in <out>/images/<service>/image.tar. The built: section
of fleet.lock records its inputs, outputs and image digest. With --check,
rebuild and report any differences from the locked digests.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		images, err := fleet.Images(manifestDir, outDir, fleet.ImagesOptions{Check: check, Platform: platform})
		if err != nil {
			return err
		}
		for _, image := range images {
			if check {
				fmt.Printf("fleet: %s rebuilt to the locked digests; image %s\n", image.Name, image.Image)
			} else {
				fmt.Printf("fleet: %s %s image %s in %s/images/%s/image.tar; lock written\n", image.Name, image.Version, image.Image, outDir, image.Name)
			}
		}
		return nil
	},
}

var (
	push          string
	gatewayImage  string
	serviceImages []string
)

var boxCmd = &cobra.Command{
	Use:   "box",
	Short: "Build the fleet's box, every service in one container, push it and lock it",
	Long: `Build the fleet's box (fleet.yaml's box: true): the fleetbox image that runs
every service of the fleet in one container. tacplus fleet build wrote its
manifest and box lock under <out>/box, from each service's box: section, the
fleet's closure and the lock, and recorded both in fleet.lock; this refuses a
box that is not that lock's.

The gateway's image is the one tacplus fleet gateway built, pushed by the
pipeline to <registry>/gateway (or --gateway-image), by its locked digest.
Each declared fleet-built service's image is the one tacplus fleet images
built for the box's platform, pushed by the pipeline to <registry>/<service>,
by its locked digest. Use --service-image NAME=REF to supply its pushed ref.

The fleetbox image dependencies.yaml pins writes the box's Dockerfile (fleetbox
image), and tacplus-image-build builds it for linux/<this machine's arch> and
pushes it to <registry>/box. fleet.lock's box: section records the image by
digest. It runs in the build image.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		refs := make(map[string]string, len(serviceImages))
		for _, pair := range serviceImages {
			name, ref, ok := strings.Cut(pair, "=")
			if !ok || name == "" || ref == "" || strings.Contains(ref, "=") {
				return fmt.Errorf("--service-image expects NAME=REF, got %q", pair)
			}
			if _, exists := refs[name]; exists {
				return fmt.Errorf("--service-image given twice for %q", name)
			}
			refs[name] = ref
		}
		b, err := fleet.Box(manifestDir, outDir, fleet.BoxOptions{Push: push, GatewayImage: gatewayImage, ServiceImages: refs})
		if err != nil {
			return err
		}
		fmt.Printf("fleet: box %s pushed; lock written\n", b.Image)
		return nil
	},
}

func short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}

func init() {
	buildCmd.Flags().StringVar(&manifestDir, "manifest-dir", ".", "deployment repo directory holding fleet.yaml and dependencies.yaml")
	buildCmd.Flags().StringVar(&outDir, "out", "build", "output directory (merged protos land in <out>/proto)")
	buildCmd.Flags().BoolVar(&check, "check", false, "report newer patches and minors of every service, change nothing; fail when re-locking would change fleet.lock")
	rootCmd.AddCommand(buildCmd)

	gatewayCmd.Flags().StringVar(&manifestDir, "manifest-dir", ".", "deployment repo directory holding fleet.lock")
	gatewayCmd.Flags().StringVar(&outDir, "out", "build", "tacplus fleet build's output directory (the merged protos in <out>/proto); the gateway builds in <out>/gateway")
	gatewayCmd.Flags().BoolVar(&check, "check", false, "rebuild and fail when any digest differs from fleet.lock's gateway: section, changing nothing")
	gatewayCmd.Flags().BoolVar(&clientsOnly, "clients-only", false, "build only the clients this host builds (the macos runner's darwin/arm64), into <out>/gateway/clients; no image, no lock")
	gatewayCmd.Flags().StringVar(&prebuilt, "prebuilt", "", "a clients directory the macos runner built (its <out>/gateway/clients), for the targets this host does not build")
	gatewayCmd.Flags().StringVar(&platform, "platform", "", "the image's platform, linux/amd64 or linux/arm64 (default this machine's); --check rebuilds for it and compares it with the lock's")
	rootCmd.AddCommand(gatewayCmd)

	imagesCmd.Flags().StringVar(&manifestDir, "manifest-dir", ".", "deployment repo directory holding fleet.lock")
	imagesCmd.Flags().StringVar(&outDir, "out", "build", "fleet build's output directory containing the merged protos in <out>/proto")
	imagesCmd.Flags().BoolVar(&check, "check", false, "rebuild and compare each service with fleet.lock's built: section")
	imagesCmd.Flags().StringVar(&platform, "platform", "", "image platform, linux/amd64 or linux/arm64 (default this machine's)")
	rootCmd.AddCommand(imagesCmd)

	boxCmd.Flags().StringVar(&manifestDir, "manifest-dir", ".", "deployment repo directory holding fleet.lock")
	boxCmd.Flags().StringVar(&outDir, "out", "build", "tacplus fleet build's output directory (the box's manifest and box lock in <out>/box)")
	boxCmd.Flags().StringVar(&push, "push", "", "the registry the box is pushed to, as <registry>/box (required)")
	boxCmd.Flags().StringVar(&gatewayImage, "gateway-image", "", "where the gateway image tacplus fleet gateway built was pushed, by digest (default <registry>/gateway@<its locked digest>)")
	boxCmd.Flags().StringArrayVar(&serviceImages, "service-image", nil, "the pushed `NAME=REF` for a service built by tacplus fleet images (default <registry>/<service>@<its locked digest>, pushed by the pipeline); repeat for each override")
	rootCmd.AddCommand(boxCmd)
}

// GetCmd returns the fleet command for use as a subcommand.
func GetCmd() *cobra.Command { return rootCmd }
