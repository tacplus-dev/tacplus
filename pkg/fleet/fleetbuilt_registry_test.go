// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/registry"
)

const fleetBuiltReason = "uses the merged fleet types"

func registerFleetBuilt(t *testing.T, dir, name string) {
	t.Helper()
	reg, err := registry.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetFleetBuilt(name, fleetBuiltReason); err != nil {
		t.Fatal(err)
	}
	if err := reg.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestBuildFleetBuiltAlongsideRelease(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
	declareFleetBuilt(t, beta, "go", "FROM scratch\n")
	release(t, strings.TrimPrefix(beta, "file://"), "v1.2.11")
	commit := commitOfTag(t, beta, "v1.2.11")
	lookup := releaseImage
	t.Cleanup(func() { releaseImage = lookup })
	releaseImage = func(repo, version string) (string, error) {
		if repo == beta {
			t.Fatalf("releaseImage called for beta %s", version)
		}
		return lookup(repo, version)
	}
	manifest := filepath.Join(fl, ManifestFile)
	data := goldenRead(t, manifest)
	for _, mode := range []string{"default", "release"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "release" {
				write(t, manifest, "images: release\n"+data)
			}
			res, err := Build(fl, filepath.Join(root, "out"))
			if err != nil {
				t.Fatal(err)
			}
			a, b := res.Lock.Services[0], res.Lock.Services[1]
			wantImage, _ := fakeImage(a.Repo, "1.0.0")
			if a.Name != "alpha" || a.Image != wantImage || a.ImageFrom != ImageFromRelease {
				t.Fatalf("alpha lock = %+v, want release image %q", a, wantImage)
			}
			if b.Name != "beta" || b.Commit != commit || b.Image != "" || b.ImageFrom != ImageFromFleet || b.FleetBuiltBy != FleetBuiltByDeclared || !b.FleetBuilt {
				t.Fatalf("beta lock = %+v, want fleet-built at %s", b, commit)
			}
			if merged := goldenRead(t, filepath.Join(res.ProtoDir, "registry.yaml")); strings.Contains(merged, "fleet_built") {
				t.Fatalf("merged registry carries an authority's reason:\n%s", merged)
			}
			report, err := Check(fl)
			if err != nil {
				t.Fatal(err)
			}
			if report[0].ImageColumn() != "release" || report[1].ImageColumn() != "fleet (fleet-built)" {
				t.Fatalf("image columns = %q, %q", report[0].ImageColumn(), report[1].ImageColumn())
			}
		})
	}
}

func TestBuildReleaseRecordWithoutFleetBuilt(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	commit := commitOnMain(t, beta)
	image := mainImage("beta", commit)
	write(t, filepath.Join(fl, ReleasesFile), "releases:\n  - {name: beta, commit: "+commit+", image: "+image+"}\n")
	res, err := Build(fl, filepath.Join(root, "out"))
	if err != nil {
		t.Fatal(err)
	}
	if b := res.Lock.Services[1]; b.Name != "beta" || !b.Pinned || b.Commit != commit || b.Image != image || b.ImageFrom != ImageFromRelease || b.FleetBuiltBy != "" || b.FleetBuilt {
		t.Fatalf("beta lock = %+v, want release record at %s with image %s", b, commit, image)
	}
	write(t, filepath.Join(fl, ReleasesFile), "releases:\n  - {name: beta, commit: "+commit+"}\n")
	if _, err := Build(fl, filepath.Join(root, "out")); err == nil || !strings.Contains(err.Error(), "by digest") {
		t.Fatalf("missing release image: %v", err)
	}
	if _, err := Check(fl); err == nil || !strings.Contains(err.Error(), "by digest") {
		t.Fatalf("check missing release image: %v", err)
	}
}

func TestBuildFleetBuiltDisagreement(t *testing.T) {
	for _, side := range []string{"registry", "declaration"} {
		t.Run(side, func(t *testing.T) {
			root := t.TempDir()
			fl, beta := twoServiceFleet(t, root, "1.2")
			reg := filepath.Join(root, "registry")
			declared := side == "declaration"
			var want string
			if declared {
				declareFleetBuilt(t, beta, "go", "FROM scratch\n")
				want = "its tacplus.yaml declares fleet-built: true but no registry the fleet names (" + reg + ") carries fleet_built for it; register it: tacplus registry register beta --fleet-built WHY"
			} else {
				registerFleetBuilt(t, reg, "beta")
				want = fmt.Sprintf("the registry carries fleet_built (%q) but its tacplus.yaml at that commit does not declare fleet-built: true; release beta with the declaration, or drop fleet_built from the registry", fleetBuiltReason)
			}
			release(t, strings.TrimPrefix(beta, "file://"), "v1.2.11")
			commit := commitOfTag(t, beta, "v1.2.11")
			want = `fleet: service "beta" 1.2.11 (commit ` + commit[:12] + "): " + want
			lookup := releaseImage
			t.Cleanup(func() { releaseImage = lookup })
			releaseImage = func(repo, version string) (string, error) {
				if repo == beta {
					t.Fatalf("releaseImage called before checking beta %s", version)
				}
				return lookup(repo, version)
			}
			out := filepath.Join(root, "out")
			manifest := filepath.Join(fl, ManifestFile)
			data := goldenRead(t, manifest)
			for _, mode := range []string{"default", "release", "source"} {
				t.Run(mode, func(t *testing.T) {
					if mode != "default" {
						write(t, manifest, "images: "+mode+"\n"+data)
					}
					res, err := Build(fl, out)
					if mode == "source" {
						if err != nil {
							t.Fatal(err)
						}
						if b := res.Lock.Services[1]; b.Name != "beta" || b.Commit != commit || b.Image != "" || b.ImageFrom != ImageFromFleet || b.FleetBuiltBy != FleetBuiltByImagesSource || b.FleetBuilt != declared {
							t.Fatalf("beta lock = %+v, want source build at %s, declared = %t", b, commit, declared)
						}
						return
					}
					if err == nil || err.Error() != want {
						t.Fatalf("got %v, want %s", err, want)
					}
					for _, dir := range []string{fl, filepath.Join(out, "proto")} {
						if _, err := os.Stat(filepath.Join(dir, LockFile)); !os.IsNotExist(err) {
							t.Errorf("refused build: stat %s/%s = %v", dir, LockFile, err)
						}
					}
				})
			}
		})
	}
}

func TestBuildRegistryFleetBuiltGateway(t *testing.T) {
	fl, out := gatewayFleet(t, "  webapp: {dir: web, title: Echo}\n", echoWebapp)
	registerFleetBuilt(t, filepath.Join(filepath.Dir(fl), "registry"), GatewayService)
	res, err := Build(fl, out)
	if err != nil {
		t.Fatal(err)
	}
	if g := res.Lock.Services[0]; g.Name != GatewayService || g.Image != "" || g.ImageFrom != ImageFromFleet || g.FleetBuiltBy != FleetBuiltByGateway || g.FleetBuilt {
		t.Fatalf("gateway lock = %+v", g)
	}
}

func TestBuildRejectsUndeclaredFleetInputs(t *testing.T) {
	for _, input := range []string{"grpc-servers", "grpc-clients", "states", "records", "auth_services_from_fleet"} {
		t.Run(input, func(t *testing.T) {
			root := t.TempDir()
			fl, beta := twoServiceFleet(t, root, "1.2")
			dir := strings.TrimPrefix(beta, "file://")
			config := filepath.Join(dir, "tacplus.yaml")
			if input == "auth_services_from_fleet" {
				contract := filepath.Join(dir, "proto", "services", "beta.proto")
				write(t, contract, strings.Replace(goldenRead(t, contract), `auth_services: ["*"]`, input+": true", 1))
			} else {
				write(t, config, goldenRead(t, config)+input+": all\n")
			}
			release(t, dir, "v1.2.11")
			manifest := filepath.Join(fl, ManifestFile)
			data := goldenRead(t, manifest)
			out := filepath.Join(root, "out")
			_, err := Build(fl, out)
			if err == nil || !strings.Contains(err.Error(), `service "beta"`) || !strings.Contains(err.Error(), input) || !strings.Contains(err.Error(), "fleet-built: true") {
				t.Fatalf("got %v, want refusal naming beta, %s and the missing declaration", err, input)
			}
			for _, d := range []string{fl, filepath.Join(out, "proto")} {
				if _, err := os.Stat(filepath.Join(d, LockFile)); !os.IsNotExist(err) {
					t.Fatalf("refused build left a lock in %s: %v", d, err)
				}
			}
			write(t, manifest, "images: source\n"+data)
			if _, err := Build(fl, out); err != nil {
				t.Fatal(err)
			}
			registerFleetBuilt(t, filepath.Join(root, "registry"), "beta")
			write(t, config, goldenRead(t, config)+"fleet-built: true\n")
			write(t, filepath.Join(dir, "Dockerfile"), "FROM scratch\n")
			release(t, dir, "v1.2.12")
			write(t, manifest, "images: release\n"+data)
			res, err := Build(fl, out)
			if err != nil {
				t.Fatal(err)
			}
			if b := res.Lock.Services[1]; b.FleetBuiltBy != FleetBuiltByDeclared || b.Image != "" {
				t.Fatalf("beta lock = %+v", b)
			}
		})
	}
}

// A hosted surface can name the physical service by its proto package
// even when the registry uses a different service name.
func TestStampFleetAuthRefusesReleasedHost(t *testing.T) {
	merged := t.TempDir()
	write(t, filepath.Join(merged, "registry.yaml"), "services: [{name: beta, id: 102}]\n")
	write(t, filepath.Join(merged, "services", "billing.proto"), `syntax = "proto3";
package billing;
import "sys/spec.proto";
option (spec.service) = {name: "beta"};
`)
	surface := `syntax = "proto3";
package payments;
import "sys/spec.proto";
message PingRequest { string m = 1; }
service Payments {
    option (spec.service_s2s) = {label: "billing", auth_services_from_fleet: true};
    rpc Ping(PingRequest) returns (PingRequest);
}
`
	path := filepath.Join(merged, "services", "payments.proto")
	write(t, path, surface)
	err := stampFleetAuth(merged, map[string]bool{"beta": true}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "payments.Payments") || !strings.Contains(err.Error(), `service "beta"`) {
		t.Fatalf("got %v, want refusal naming beta and payments.Payments", err)
	}

	write(t, path, strings.Replace(surface, `label: "billing", `, "", 1))
	err = stampFleetAuth(merged, map[string]bool{"beta": true}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `unknown host "payments"`) {
		t.Fatalf("surface with no identity or known package was accepted: %v", err)
	}
	err = stampFleetAuth(merged, map[string]bool{"payments": true}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `service "payments"`) {
		t.Fatalf("surface hosted by a released package was accepted: %v", err)
	}
}

// File identities are registry names. Only hosted surfaces route by label.
func TestStampFleetAuthOwner(t *testing.T) {
	for _, tc := range []struct {
		name, label, want string
	}{
		{"local identity shadows another package", "", ""},
		{"hosted surface routes by package", "billing", `service "beta"`},
		{"unknown host", "missing", `unknown host "missing"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := t.TempDir()
			write(t, filepath.Join(merged, "registry.yaml"), "services: [{name: beta, id: 102}, {name: billing, id: 103}]\n")
			write(t, filepath.Join(merged, "services", "billing.proto"), `syntax = "proto3";
package billing;
import "sys/spec.proto";
option (spec.service) = {name: "beta"};
`)
			write(t, filepath.Join(merged, "services", "payments.proto"), `syntax = "proto3";
package payments;
import "sys/spec.proto";
option (spec.service) = {name: "billing"};
message PingRequest { string m = 1; }
service Payments {
    option (spec.service_s2s) = {label: "`+tc.label+`", auth_services_from_fleet: true};
    rpc Ping(PingRequest) returns (PingRequest);
}
`)
			err := stampFleetAuth(merged, map[string]bool{"beta": true, "billing": false}, nil, nil)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "payments.Payments") {
				t.Fatalf("got %v, want %s for payments.Payments", err, tc.want)
			}
		})
	}
}

func TestStampFleetAuthAmbiguousPackage(t *testing.T) {
	merged := t.TempDir()
	write(t, filepath.Join(merged, "registry.yaml"), "services: [{name: beta, id: 102}, {name: gamma, id: 103}]\n")
	for _, name := range []string{"beta", "gamma"} {
		write(t, filepath.Join(merged, "services", name+".proto"), `syntax = "proto3";
package billing;
import "sys/spec.proto";
option (spec.service) = {name: "`+name+`"};
`)
	}
	write(t, filepath.Join(merged, "services", "payments.proto"), `syntax = "proto3";
package payments;
import "sys/spec.proto";
message PingRequest { string m = 1; }
service Payments {
    option (spec.service_s2s) = {label: "billing", auth_services_from_fleet: true};
    rpc Ping(PingRequest) returns (PingRequest);
}
`)
	err := stampFleetAuth(merged, map[string]bool{"beta": true, "gamma": false}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), `ambiguous host "billing"`) {
		t.Fatalf("got %v, want ambiguous host refusal", err)
	}
}
