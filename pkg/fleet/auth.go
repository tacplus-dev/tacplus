// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package fleet

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"go.uber.org/zap"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/fsroot"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/registry"
)

var fromFleetRe = regexp.MustCompile(`auth_services_from_fleet(?:_allowlist)?\s*:\s*true`)

// stampFleetAuth rewrites, in the merged tree, every (spec.service_s2s) that
// declares auth_services_from_fleet: its auth_services becomes the sorted set
// of fleet services that declare (spec.grpc_s2s_client) of it (or
// all_grpc_s2s_clients). The contract repo never carries one fleet's list; the
// tree each service is generated from does. A service nobody in the fleet
// calls keeps the flag and so admits no callers, which is the fail-closed
// answer, and is logged. An all_grpc_s2s_clients caller is admitted only where
// the product layer allows its edge (#475): it asks for every client the edge
// table allows, never a refused one.
// auth_services_from_fleet_allowlist admits only explicitly listed fleet
// services that declare a client for this exact service.
// originals, when supplied, preserves the input to each rewritten file so
// clients built outside the fleet can be compared with the published contract.
func stampFleetAuth(mergedDir string, released map[string]bool, originals map[string][]byte, allowlist map[string][]string) error {
	root, cleanup, err := registry.PrepareDescriptorRoot(mergedDir)
	if err != nil {
		return fmt.Errorf("fleet: preparing descriptors: %w", err)
	}
	defer cleanup()
	dp, err := parser.NewDescriptorParser(root)
	if err != nil {
		return fmt.Errorf("fleet: parsing merged protos: %w", err)
	}
	if err := parser.ValidateServiceSurfaces(dp); err != nil {
		return err
	}
	unmatched := maps.Clone(allowlist)
	files := dp.GetAllFiles()
	layers := parser.ServiceLayers(dp)

	// Who calls whom, by "pkg.Service".
	packageOwners := map[string]string{}
	callers := map[string]map[string]bool{}
	var callsAll []string
	for relPath, fd := range files {
		if _, known := released[fd.ServiceName]; known {
			if prev, ok := packageOwners[fd.Package]; ok && prev != fd.ServiceName {
				packageOwners[fd.Package] = "" // A label alone cannot select a host.
			} else {
				packageOwners[fd.Package] = fd.ServiceName
			}
		}
		if len(fd.GrpcS2SClients) == 0 && !fd.AllGrpcS2SClients {
			continue
		}
		if fd.ServiceName == "" {
			return fmt.Errorf("fleet: %s declares an S2S client but no (spec.service) identity to admit as a caller", relPath)
		}
		if fd.AllGrpcS2SClients {
			callsAll = append(callsAll, fd.ServiceName)
		}
		for _, target := range fd.GrpcS2SClients {
			if callers[target] == nil {
				callers[target] = map[string]bool{}
			}
			callers[target][fd.ServiceName] = true
		}
	}

	for _, relPath := range slices.Sorted(maps.Keys(files)) {
		fd := files[relPath]
		for i := range fd.Services {
			svc := &fd.Services[i]
			if !svc.AuthServicesFromFleet && !svc.AuthServicesFromFleetAllowlist {
				continue
			}
			key := fd.Package + "." + svc.Name
			// The release lacks this fleet's caller list, even if the list
			// currently happens to be empty.
			// A file's own identity is already a registry name. A hosted
			// surface instead routes to the physical service by package.
			owner := fd.ServiceName
			if svc.HostLabel != "" || owner == "" {
				label := cmp.Or(svc.HostLabel, fd.Package)
				var found bool
				owner, found = packageOwners[label]
				if !found {
					owner = label
				} else if owner == "" {
					return fmt.Errorf("fleet: ambiguous host %q for auth_services_from_fleet on %s in %s", label, key, relPath)
				}
			}
			isRelease, known := released[owner]
			if len(released) != 0 && !known {
				return fmt.Errorf("fleet: unknown host %q for auth_services_from_fleet on %s in %s", owner, key, relPath)
			}
			if isRelease {
				mode := "auth_services_from_fleet"
				if svc.AuthServicesFromFleetAllowlist {
					mode = "auth_services_from_fleet_allowlist"
				}
				return fmt.Errorf("fleet: service %q needs %s for %s in %s; declare fleet-built: true and register it", owner, mode, key, relPath)
			}
			set := map[string]bool{}
			if svc.AuthServicesFromFleetAllowlist {
				delete(unmatched, key)
				for _, who := range allowlist[key] {
					if !callers[key][who] {
						return fmt.Errorf("fleet: s2s-allowlist for %s: %q must declare an explicit grpc_s2s_client", key, who)
					}
					set[who] = true
				}
			} else {
				for who := range callers[key] {
					set[who] = true
				}
				target := layers[fd.Package]
				if fd.ServiceName != "" {
					target = layers[fd.ServiceName]
				}
				for _, who := range callsAll {
					if parser.S2SEdgeRefusal(layers[who], target) != "" {
						continue
					}
					set[who] = true
				}
			}
			if len(set) == 0 {
				warning := "no service in the fleet declares a client of this service; it admits no callers"
				if svc.AuthServicesFromFleetAllowlist {
					warning = "no approved callers in this fleet"
				}
				zap.L().Warn(warning, zap.String("service", key))
				continue
			}
			var list []string
			for who := range set {
				list = append(list, who)
			}
			sort.Strings(list)
			if err := rewriteAuthServices(mergedDir, relPath, svc.Name, list, originals); err != nil {
				return fmt.Errorf("fleet: stamping callers of %s: %w", key, err)
			}
			zap.L().Info("fleet caller list stamped", zap.String("service", key), zap.Strings("auth_services", list))
		}
	}
	if len(unmatched) > 0 {
		return fmt.Errorf("fleet: s2s-allowlist targets without auth_services_from_fleet_allowlist: %s", strings.Join(slices.Sorted(maps.Keys(unmatched)), ", "))
	}
	return nil
}

// rewriteAuthServices replaces a fleet caller annotation inside the named
// service's block with the literal list, in the proto at rel under dir.
func rewriteAuthServices(dir, rel, serviceName string, list []string, originals map[string][]byte) error {
	path := filepath.Join(dir, rel)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if originals != nil && originals[rel] == nil {
		originals[rel] = data
	}
	text := string(data)
	start := strings.Index(text, "service "+serviceName+" {")
	if start < 0 {
		return fmt.Errorf("%s: service %s not found", path, serviceName)
	}
	open := start + len("service "+serviceName+" ")
	end := matchingBrace(text, open)
	if end < 0 {
		return fmt.Errorf("%s: service %s has no closing brace", path, serviceName)
	}
	body := text[open:end]
	if !fromFleetRe.MatchString(body) {
		return fmt.Errorf("%s: service %s declares no auth_services_from_fleet in its text", path, serviceName)
	}
	quoted := make([]string, len(list))
	for i, s := range list {
		quoted[i] = `"` + s + `"`
	}
	body = fromFleetRe.ReplaceAllLiteralString(body, "auth_services: ["+strings.Join(quoted, ", ")+"]")
	return fsroot.WriteFile(dir, path, []byte(text[:open]+body+text[end:]), 0o644)
}

// matchingBrace returns the index of the brace closing the one at open, or -1.
func matchingBrace(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}
