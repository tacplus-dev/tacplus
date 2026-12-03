// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// remoteAuthServiceName is what a remote_auth_services entry may be: one
// service's name, the label its identity carries. Never a pattern, "*" or a
// workload path: a site's caller is admitted by name or not at all.
var remoteAuthServiceName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ValidateRemoteS2S enforces the remote S2S contract at generation time
// (tacplus#204). remote_auth_services names services only. A file declaring a
// remote client (spec.grpc_s2s_client {remote: true}) carries the
// (spec.service) identity it sends, and when the target's proto is in the run,
// the target is a (spec.service_s2s) surface whose remote_auth_services admits
// that identity: a remote client its peer would refuse fails here, not at its
// first call. The fleet build runs it over the merged tree too.
func ValidateRemoteS2S(dp *DescriptorParser) error {
	if dp == nil {
		return nil
	}
	files := dp.GetAllFiles()
	surfaces := map[string]*ServiceDescriptor{}
	var errs []string
	for _, fd := range files {
		for si := range fd.Services {
			svc := &fd.Services[si]
			key := fd.Package + "." + svc.Name
			surfaces[key] = svc
			for _, entry := range svc.RemoteAuthServices {
				if !remoteAuthServiceName.MatchString(entry) {
					errs = append(errs, fmt.Sprintf("%s: remote_auth_services entry %q is not a service name; a remote caller is admitted only by its name (no \"*\", pattern or workload)",
						key, entry))
				}
			}
		}
	}
	for relPath, fd := range files {
		if len(fd.RemoteGrpcS2SClients) == 0 {
			continue
		}
		if fd.ServiceName == "" {
			errs = append(errs, fmt.Sprintf("%s declares a remote client but no (spec.service) identity for its peer to admit", relPath))
			continue
		}
		for _, target := range fd.RemoteGrpcS2SClients {
			svc, ok := surfaces[target]
			if !ok {
				continue // not in the run: its client is resolved, or refused, where every S2S client is
			}
			if !svc.IsS2S {
				errs = append(errs, fmt.Sprintf("%s declares a remote client of %s, which is no (spec.service_s2s) surface; only a service-to-service surface is reached from another site",
					fd.ServiceName, target))
				continue
			}
			if !slices.Contains(svc.RemoteAuthServices, fd.ServiceName) {
				errs = append(errs, fmt.Sprintf("%s declares a remote client of %s, whose remote_auth_services does not admit %q: add it there, or the peer refuses every call",
					fd.ServiceName, target, fd.ServiceName))
			}
		}
	}
	if len(errs) > 0 {
		// GetAllFiles is a map: sort so the message is identical run-to-run.
		sort.Strings(errs)
		return fmt.Errorf("remote S2S errors:\n  %s", strings.Join(errs, "\n  "))
	}
	return nil
}

// RemoteAuthForMethod is the list of remote callers one rpc admits: the
// surface's remote_auth_services, narrowed to those the rpc's own
// (spec.rpc).auth_services admits when it declares any (a remote caller passes
// both lists, D4 on tacplus#204). Patterns match whole, as the authorizers
// match auth_services; "*" admits every named service. A generated server
// registers it per method, and the authorizer matches a remote caller's
// service path against it exactly.
func RemoteAuthForMethod(remote, methodAuth []string) []string {
	if len(methodAuth) == 0 {
		if len(remote) == 0 {
			return nil
		}
		return append([]string(nil), remote...)
	}
	var out []string
	for _, name := range remote {
		for _, pattern := range methodAuth {
			if pattern == "*" {
				out = append(out, name)
				break
			}
			re, err := regexp.Compile("^(?:" + pattern + ")$")
			if err != nil {
				continue // ValidateAuthServicePatterns refuses it first
			}
			if re.MatchString(name) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}
