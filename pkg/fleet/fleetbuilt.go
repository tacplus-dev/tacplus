// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/registry"
)

// image_from follows the image the lock holds, so the two always agree.
// fleet_built records the service's own declaration at its locked commit.
// Under images: release the fleet locks a declared service by commit alone,
// as it does for the gateway. fleet_built_by records why it builds the image.

// The values of LockedService.ImageFrom.
const (
	ImageFromRelease = "release"
	ImageFromFleet   = "fleet"
)

// The values of LockedService.FleetBuiltBy.
const (
	FleetBuiltByGateway      = "gateway"
	FleetBuiltByDeclared     = "fleet-built"
	FleetBuiltByImagesSource = "images-source"
)

// imageFrom is where the image of the service name, locked with image, comes
// from, and why when the fleet builds it. declaredRelease is a fleet-built
// declaration under images: release (including the default).
func imageFrom(name, image string, declaredRelease bool) (from, by string) {
	if image != "" {
		return ImageFromRelease, ""
	}
	if name == GatewayService {
		return ImageFromFleet, FleetBuiltByGateway
	}
	if declaredRelease {
		return ImageFromFleet, FleetBuiltByDeclared
	}
	return ImageFromFleet, FleetBuiltByImagesSource
}

// A released image must never run against types it was not built with, so the
// authority and the locked declaration must agree. images: source skips this check.
func checkFleetBuiltAgrees(union *registry.Registry, registries []string, name, version, commit string, declared bool) error {
	var why string
	if e, ok := union.ServiceEntry(name); ok {
		why = e.FleetBuilt
	}
	if (why != "") == declared {
		return nil
	}
	if why != "" {
		return fmt.Errorf("fleet: service %q %s (commit %.12s): the registry carries fleet_built (%q) but its tacplus.yaml at that commit does not declare fleet-built: true; release %s with the declaration, or drop fleet_built from the registry", name, version, commit, why, name)
	}
	return fmt.Errorf("fleet: service %q %s (commit %.12s): its tacplus.yaml declares fleet-built: true but no registry the fleet names (%s) carries fleet_built for it; register it: tacplus registry register %s --fleet-built WHY", name, version, commit, strings.Join(registries, ", "), name)
}

type imageRecipe func(*imageBuild, string, string) error

// fleetImageRecipes are shared by the lock-time input check and the build.
var fleetImageRecipes = []struct {
	language string
	build    imageRecipe
}{
	{"go", (*imageBuild).goService},
	{"rust", (*imageBuild).rustService},
	{"java", (*imageBuild).javaService},
}

// checkFleetImageInputs checks that a declared service's checkout at its
// locked commit holds what its image is built from: a Dockerfile at the root
// with every base image by digest, and a language with a recipe.
func checkFleetImageInputs(implDir, language string) error {
	dockerfile, err := os.ReadFile(filepath.Join(implDir, "Dockerfile"))
	if os.IsNotExist(err) {
		return fmt.Errorf("no Dockerfile at the repository root: the fleet builds its image from the Dockerfile at its locked commit; add one, or unset fleet-built")
	}
	if err != nil {
		return err
	}
	if _, err := baseImages("its", string(dockerfile)); err != nil {
		return err
	}
	_, err = fleetImageRecipe(language)
	return err
}

func fleetImageRecipe(language string) (imageRecipe, error) {
	var supported []string
	for _, recipe := range fleetImageRecipes {
		if recipe.language == language {
			return recipe.build, nil
		}
		supported = append(supported, recipe.language)
	}
	return nil, fmt.Errorf("no fleet image recipe for language %q: use a supported language (%s)", language, strings.Join(supported, ", "))
}

// ImageColumn describes the locked image in the build report.
func (s LockedService) ImageColumn() string {
	return imageColumn(s.ImageFrom, s.FleetBuiltBy, s.FleetBuilt)
}

func imageColumn(from, by string, declared bool) string {
	switch {
	case from == "":
		return "-"
	case by != "":
		return ImageFromFleet + " (" + by + ")"
	case declared && from == ImageFromRelease:
		return from + ", declared fleet-built"
	default:
		return from
	}
}
