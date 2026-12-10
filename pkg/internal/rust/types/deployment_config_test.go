// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/service"
	"github.com/tacplus-dev/tacplus/pkg/internal/proto"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// Rust discovers the config service for clients, but does not mount it on
// the config owner's server. A change here needs a network write guard.
func TestRustConfigOwnerDoesNotHostConfigStateService(t *testing.T) {
	src := t.TempDir()
	if err := os.CopyFS(src, os.DirFS("../../../../cross-test/proto-tenantslice")); err != nil {
		t.Fatal(err)
	}
	dir, err := proto.CopyAndPrepareProtoDir(src, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := proto.InjectGrpcConfigState(src, dir, dir); err != nil {
		t.Fatal(err)
	}
	if err := proto.AppendStateServiceToProtos(dir, dir); err != nil {
		t.Fatal(err)
	}
	cfg := &tactype.Config{Language: "rust", SelfPackage: "tenancy", AllStates: true}
	detected, err := detectServicesForWrapper(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range detected {
		if s.PackageName == "tenancy" && s.ServiceName == "TenancyConfigStateService" {
			found = s.SynthesizedKind == parser.SynthesizedKindState
		}
	}
	if !found {
		t.Fatal("missing synthesized tenancy.TenancyConfigStateService in Rust service discovery")
	}
	for _, s := range service.ResolveServerServices(cfg, detected) {
		if s.SynthesizedKind == parser.SynthesizedKindState {
			t.Fatalf("Rust now hosts %s.%s: deployment-config writes need a server-side refusal", s.PackageName, s.ServiceName)
		}
	}
}
