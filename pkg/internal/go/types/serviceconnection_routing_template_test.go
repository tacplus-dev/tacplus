// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/templates"
)

// tacplus#1246: when the last routable endpoint turned UNHEALTHY, the
// generated pool kept it active and Conn() kept returning its channel. With no
// routable endpoint, selectActive now drops the active endpoint, so Conn() is
// nil and ChannelProvider answers "no healthy endpoints available". The
// behaviour is proven by the generated chassis's own serviceconnection_test.go,
// run by the current-generation gate; this pins both in the templates.
func TestGoPoolDropsActiveWithNoRoutableEndpoint(t *testing.T) {
	src, err := templates.FS.ReadFile("go/chassis/serviceconnection/serviceconnection.go.tmpl")
	if err != nil {
		t.Fatalf("read serviceconnection chassis: %v", err)
	}
	sel := goFnBody(t, string(src), "func (sc *ServiceConnection) selectActive() {")
	noBest := sel[strings.Index(sel, "if best == nil {"):]
	noBest = noBest[:strings.Index(noBest, "\n\t\treturn\n\t}")]
	if !strings.Contains(noBest, "sc.active = nil") {
		t.Fatalf("selectActive must drop the active endpoint when none is routable:\n%s", noBest)
	}
	// It keeps the active endpoint only through a blip: connected and up by
	// the readiness window (readinessUp), never past fleetDownAfter.
	if !strings.Contains(noBest, "sc.active.readinessUp(time.Now())") {
		t.Fatalf("selectActive must keep the active endpoint only within the readiness window:\n%s", noBest)
	}

	tests, err := templates.FS.ReadFile("go/chassis/serviceconnection/serviceconnection_test.go.tmpl")
	if err != nil {
		t.Fatalf("read serviceconnection chassis tests: %v", err)
	}
	for _, want := range []string{
		"func TestUnhealthyLastEndpointIsNotRouted(t *testing.T) {",
		"func TestDegradedLastEndpointStaysRouted(t *testing.T) {",
		"func TestUnhealthyActiveEndpointHandsOver(t *testing.T) {",
		"func TestTenantConnUnhealthyLastEndpointIsNotRouted(t *testing.T) {",
		"func TestUnhealthyBlipKeepsActiveEndpoint(t *testing.T) {",
		"func TestNeverHealthyEndpointIsNotRouted(t *testing.T) {",
	} {
		if !strings.Contains(string(tests), want) {
			t.Fatalf("serviceconnection chassis tests missing %q", want)
		}
	}
}
