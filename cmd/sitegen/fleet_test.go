// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

var fleetRegistry = flag.String("fleet-registry", "", "also check the fleet table against this global registry.yaml")

func TestFleetTableIsCurrent(t *testing.T) {
	doc, err := os.ReadFile(repoRoot + "/docs/USER.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(doc), "\n### Which services a fleet builds\n")
	if !found {
		t.Fatal("missing fleet build section")
	}
	section, _, _ = strings.Cut(section, "\n### ")
	data, err := os.ReadFile(filepath.Join(repoRoot, fleetSnapshot))
	if err != nil {
		t.Fatal(err)
	}
	var services map[string]string
	if err := yaml.Unmarshal(data, &services); err != nil {
		t.Fatal(err)
	}
	if *fleetRegistry != "" {
		current, err := publicFleetServices(*fleetRegistry)
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(current, services) {
			t.Fatal("public registry entries changed: rerun sitegen -fleet-registry")
		}
	}
	want, err := withFleetTable(section, services)
	if err != nil {
		t.Fatal(err)
	}
	if section != want {
		t.Fatal("docs/USER.md fleet table is stale: rerun sitegen -fleet-registry")
	}
}

func TestFleetTableFromAuthority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	data := `scope: global
services:
  - {name: zulu, visibility: public}
  - {name: hidden, visibility: private, fleet_built: hidden-reason}
  - {name: unspecified, fleet_built: hidden-reason}
  - {name: alpha, visibility: public, product: omitted, fleet_built: "handles A | B"}
vservices:
  - {name: virtual, visibility: public}
`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	services, err := publicFleetServices(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "| Service | Image source | Why |\n|---|---|---|\n" +
		"| alpha | Fleet | handles A \\| B |\n" +
		"| zulu | Release | No `fleet_built` declaration. |\n"
	if got := fleetTable(services); got != want {
		t.Fatalf("fleet table:\n%s\nwant:\n%s", got, want)
	}
	for _, scope := range []string{"private", ""} {
		if err := os.WriteFile(path, []byte(strings.Replace(data, "global", scope, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := publicFleetServices(path); err == nil {
			t.Errorf("accepted registry with scope %q", scope)
		}
	}
}
