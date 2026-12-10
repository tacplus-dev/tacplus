// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

// image_from follows the image the lock holds, so the two always agree.
// fleet_built records the service's own declaration. This tacplus still locks
// a declared service's release image under images: release and warns about it.
// Acting on the declaration is the next increment of tacplus#1038.

// The values of LockedService.ImageFrom.
const (
	ImageFromRelease = "release"
	ImageFromFleet   = "fleet"
)

// The values of LockedService.FleetBuiltBy.
const (
	FleetBuiltByGateway      = "gateway"
	FleetBuiltByImagesSource = "images-source"
)

// imageFrom is where the image of the service name, locked with image, comes
// from, and why when the fleet builds it.
func imageFrom(name, image string) (from, by string) {
	if image != "" {
		return ImageFromRelease, ""
	}
	if name == GatewayService {
		return ImageFromFleet, FleetBuiltByGateway
	}
	return ImageFromFleet, FleetBuiltByImagesSource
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
