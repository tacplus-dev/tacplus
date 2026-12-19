// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// Package servicetarget decides a build's generation target: service or client.
//
// A Go, Java or Rust build is a service target when it generates a
// ServiceManager that is a fleet service, not a c2d daemon. Every other build
// is a client target: a c2d daemon, a build with no ServiceManager, and
// Python and TypeScript always. The Go, Java and Rust generators call
// HasServiceManager to decide whether to emit the ServiceManager and IsService
// for the IsService value in both the chassis's and the ServiceManager's
// template data, so the client's branch and the ServiceManager's install of
// the public roots cannot drift. The typed HTTP client branches on it: on a
// service target load_pub_default_certs() trusts the fleet's pipeline-defined
// public roots, which the ServiceManager hands it; on a client target, the OS
// trust store (tacplus#1300, D7 and its c2d daemon amendment).
package servicetarget

// HasServiceManager reports whether a build generates a ServiceManager: it
// serves gRPC (c2d daemon services included), owns state, or is a workload.
// hasWorkload is a build with event-bus subscriptions; the Go, Java and Rust
// generators all pass it, so a subscription-only build (a workload such as a
// pigeon) is classified the same in each. Such a build also owns the
// ServiceHealth state proto.ResolveServiceStates injects for it in all three,
// so hasStates is set for it too.
func HasServiceManager(hasServerServices, hasC2DServerServices, hasStates, hasWorkload bool) bool {
	return hasServerServices || hasC2DServerServices || hasStates || hasWorkload
}

// IsService reports whether a build is a service target: one a ServiceManager
// hosts in the fleet, that is a ServiceManager that is not a c2d daemon's.
// Every other build is a client target. A c2d daemon hosts service_c2d
// services on its local socket and no other server service (no TLS gRPC or
// MCP listener); it runs on a user's machine, off the fleet, so its typed HTTP
// client loads the OS trust store as a client target does, whatever else it
// does (state, peers, subscriptions). hasServerServices counts the server
// services other than c2d ones, hasC2DServerServices the hosted c2d ones.
func IsService(hasServerServices, hasC2DServerServices, hasStates, hasWorkload bool) bool {
	if hasC2DServerServices && !hasServerServices {
		return false
	}
	return HasServiceManager(hasServerServices, hasC2DServerServices, hasStates, hasWorkload)
}
