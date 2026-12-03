// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"sort"
	"strings"
)

// Which services a fleet builds (#1038). A service generated from its own
// contract and its depends' runs the image its release published, as is. A
// service that handles the fleet's own types (the state host holds every
// service's config and state, the gateway dispatches to every surface) cannot:
// its release was generated without this fleet, so the fleet builds it from
// its tag's commit against the merged protos. The service says so itself,
// fleet-built: true in its tacplus.yaml, and the registry carries it
// (fleet_built: <why>); either is enough, so a fleet never guesses. The
// gateway is always the fleet's: tacplus fleet gateway builds its image.
//
// The build checks the declaration against what the generation reads: a
// service whose tacplus.yaml widens its scope to the whole fleet, or whose
// contract has the fleet stamp its caller list (auth_services_from_fleet), is
// refused a release image.

// The values of LockedService.ImageFrom.
const (
	ImageFromRelease = "release"
	ImageFromFleet   = "fleet"
)

// The values of LockedService.FleetBuiltBy: why the fleet builds a service.
const (
	FleetBuiltByDeclaration  = "declaration"   // its tacplus.yaml says fleet-built: true
	FleetBuiltByRegistry     = "registry"      // its registry entry carries fleet_built
	FleetBuiltByGateway      = "gateway"       // the fleet's gateway: tacplus fleet gateway builds it
	FleetBuiltByImagesSource = "images-source" // fleet.yaml says images: source: the fleet builds every image
)

// fleetBuiltBy is why the fleet builds the service name, from its own
// declaration and its registry entry's fleet_built; empty when it does not.
// images: source is the caller's to apply: it does not make a service
// fleet-built, only its image the fleet's.
func fleetBuiltBy(name string, declared bool, registered string) string {
	switch {
	case declared:
		return FleetBuiltByDeclaration
	case registered != "":
		return FleetBuiltByRegistry
	case name == GatewayService:
		return FleetBuiltByGateway
	}
	return ""
}

// fleetRead is what one service's generation reads of the fleet.
type fleetRead struct {
	name      string
	imageFrom string
	scopes    []string // its whole-fleet scope keys ("states: all")
	stamped   []string // the "pkg.Service"s whose caller list the fleet stamps
}

// refuseReleaseImagesReadingTheFleet fails, naming each service and what of
// the fleet it reads, when a service that would run a release image is
// generated from the fleet's merged protos.
func refuseReleaseImagesReadingTheFleet(reads []fleetRead) error {
	var errs []string
	for _, r := range reads {
		if r.imageFrom != ImageFromRelease {
			continue
		}
		var what []string
		if len(r.scopes) > 0 {
			what = append(what, "its tacplus.yaml says "+strings.Join(r.scopes, ", ")+" (it is generated from every service's types in the fleet)")
		}
		for _, s := range r.stamped {
			what = append(what, "its contract's "+s+" declares auth_services_from_fleet (the fleet stamps its callers)")
		}
		if len(what) == 0 {
			continue
		}
		errs = append(errs, fmt.Sprintf("service %q would run its release image, but %s; a release image is never run against types it was not built with: declare fleet-built: true in its tacplus.yaml (and register it with --fleet-built), or build every image with images: source",
			r.name, strings.Join(what, "; ")))
	}
	if len(errs) == 0 {
		return nil
	}
	sort.Strings(errs)
	return fmt.Errorf("fleet: services that read the fleet are not fleet-built:\n  %s", strings.Join(errs, "\n  "))
}
