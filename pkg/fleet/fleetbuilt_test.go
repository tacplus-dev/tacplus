// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImageFrom(t *testing.T) {
	for _, tc := range []struct{ name, image, from, by string }{
		{"beta", "r/beta@" + mainDigest, "release", ""},
		{GatewayService, "r/gateway@" + mainDigest, "release", ""},
		{GatewayService, "", "fleet", "gateway"},
		{"beta", "", "fleet", "images-source"},
	} {
		if from, by := imageFrom(tc.name, tc.image); from != tc.from || by != tc.by {
			t.Errorf("imageFrom(%q, %q) = (%q, %q), want (%q, %q)", tc.name, tc.image, from, by, tc.from, tc.by)
		}
	}
}

func TestBuildRecordsFleetBuiltDeclaration(t *testing.T) {
	root := t.TempDir()
	fl, beta := twoServiceFleet(t, root, "1.2")
	dir := strings.TrimPrefix(beta, "file://")
	write(t, filepath.Join(dir, "tacplus.yaml"), "language: go\nsrc: proto\noutput-dir: model\nfleet-built: true\n")
	release(t, dir, "v1.2.11")
	image, _ := fakeImage(beta, "1.2.11")
	manifest := filepath.Join(fl, ManifestFile)
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ images, image, from, by, column string }{
		{"release", image, "release", "", "release, declared fleet-built"},
		{"source", "", "fleet", "images-source", "fleet (images-source)"},
	} {
		t.Run(tc.images, func(t *testing.T) {
			write(t, manifest, "images: "+tc.images+"\n"+string(data))
			res, err := Build(fl, filepath.Join(root, "out"))
			if err != nil {
				t.Fatal(err)
			}
			b := res.Lock.Services[1]
			if !b.FleetBuilt || b.Image != tc.image || b.ImageFrom != tc.from || b.FleetBuiltBy != tc.by || b.ImageColumn() != tc.column {
				t.Fatalf("beta lock = %+v, image column = %q", b, b.ImageColumn())
			}
			if tc.images == "release" {
				if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `service "beta" declares fleet-built: true but runs its release image v1.2.11`) {
					t.Fatalf("warnings = %q, want one naming beta's release", res.Warnings)
				}
			} else if len(res.Warnings) != 0 {
				t.Fatalf("warnings = %q for a source-built service", res.Warnings)
			}
			report, err := Check(fl)
			if err != nil {
				t.Fatal(err)
			}
			if a := report[1]; !a.FleetBuilt || a.ImageColumn() != tc.column || a.Stale() {
				t.Fatalf("check = %+v, image column = %q", a, a.ImageColumn())
			}
		})
	}
}
