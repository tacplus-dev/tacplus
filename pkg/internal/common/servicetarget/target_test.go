// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package servicetarget

import "testing"

func TestServiceTargetPredicate(t *testing.T) {
	for _, tc := range []struct {
		name                            string
		services, c2d, states, workload bool
		wantSM, wantService             bool
	}{
		{"nothing to serve: no ServiceManager, a client target", false, false, false, false, false, false},
		{"gRPC server", true, false, false, false, true, true},
		{"state owner", false, false, true, false, true, true},
		{"workload", false, false, false, true, true, true},
		// A subscription-only build (a pigeon) in Go, Java or Rust: each passes
		// its subscriptions, and owns the ServiceHealth state injected for it.
		{"subscription-only workload with its ServiceHealth state", false, false, true, true, true, true},
		{"everything", true, false, true, true, true, true},
		// A c2d daemon (D7 amendment): it has a ServiceManager, but is a client
		// target, whatever else it does.
		{"c2d daemon", false, true, false, false, true, false},
		{"c2d daemon with state", false, true, true, false, true, false},
		{"c2d daemon that subscribes", false, true, false, true, true, false},
		{"c2d daemon with state and a subscription", false, true, true, true, true, false},
		// A fleet service that also hosts c2d services stays a service target.
		{"gRPC server and c2d", true, true, false, false, true, true},
	} {
		if got := HasServiceManager(tc.services, tc.c2d, tc.states, tc.workload); got != tc.wantSM {
			t.Errorf("%s: HasServiceManager = %v, want %v", tc.name, got, tc.wantSM)
		}
		if got := IsService(tc.services, tc.c2d, tc.states, tc.workload); got != tc.wantService {
			t.Errorf("%s: IsService = %v, want %v", tc.name, got, tc.wantService)
		}
	}
}
