// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package proto

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// A tenant's record store declaring (spec.record_store).config_push
// (tacplus#927) holds its pushed slices as the sys record
// configpush.TenantSliceRecord: the plane's S2S half carries its write surface
// and its change feed, the C2S half nothing of it.
func recordConfigPushFixture(t *testing.T, storeOptions, pushOptions string) string {
	t.Helper()
	dir := recordWriteFixture(t)
	writeProto(t, dir, "store.proto", `syntax = "proto3";
package store;

import "sys/spec.proto";

option (spec.service) = {name: "stratum"`+storeOptions+`};
option (spec.record_store) = {no_bus_ingest: true, `+pushOptions+`};

message Ping {
  string id = 1;
  string target_tenant = 2;
}

service StratumApi {
  option (spec.service_s2s) = {};
  rpc GetPing(Ping) returns (Ping) {
    option (spec.rpc) = {principal: RPC_PRINCIPAL_SERVICE, route_field: "target_tenant"};
  }
}
`)
	return dir
}

func TestRecordPlaneOfConfigPushStoreCarriesTenantSliceRecord(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordConfigPushFixture(t, ", tenant_owned: true", "config_push: true")
	if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
		t.Fatalf("AppendRecordMapServiceToProtos: %v", err)
	}
	out, err := os.ReadFile(filepath.Join(dir, "query.proto"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(out)
	if !strings.Contains(text, `import "sys/configpush.proto";`) {
		t.Error("the plane does not import sys/configpush.proto")
	}
	s2s, c2s := text, ""
	if i := strings.Index(text, "\nservice RecordQuery {"); i >= 0 {
		s2s, c2s = text[:i], text[i:]
	}
	for _, want := range []string{
		"rpc WatchTenantSliceRecordChanges(WatchTenantSliceRecordChangesRequest) returns (stream TenantSliceRecordWatchEvent)",
		"rpc GetTenantSliceRecord(GetTenantSliceRecordRequest) returns (GetTenantSliceRecordResponse)",
		"rpc PutTenantSliceRecord(PutTenantSliceRecordRequest) returns (RecordWriteResult)",
		"rpc DeleteTenantSliceRecord(DeleteTenantSliceRecordRequest) returns (RecordWriteResult)",
		"configpush.TenantSliceRecord item = 1;",
		"int32 slice_field = 1;",
	} {
		if !strings.Contains(s2s, want) {
			t.Errorf("the S2S half lacks %q", want)
		}
	}
	if strings.Contains(c2s, "TenantSliceRecord") {
		t.Error("the C2S half carries configpush.TenantSliceRecord; it is the tenant's services' and its publisher's alone")
	}
	// The fleet's own records keep their place on both halves.
	if !strings.Contains(c2s, "rpc ListXidRow(") {
		t.Error("the C2S half lost the fleet's own records")
	}
}

func TestRecordPlaneWithoutConfigPushCarriesNoTenantSliceRecord(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordTenantRouteFixture(t, "")
	if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
		t.Fatalf("AppendRecordMapServiceToProtos: %v", err)
	}
	out, err := os.ReadFile(filepath.Join(dir, "query.proto"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "TenantSliceRecord") {
		t.Error("a store without config_push carries configpush.TenantSliceRecord")
	}
}

func TestConfigPushOnASystemRecordStoreFails(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordConfigPushFixture(t, "", "config_push: true")
	err := AppendRecordMapServiceToProtos(dir, dir, "ident")
	if err == nil || !strings.Contains(err.Error(), "config_push but is not tenant-owned") {
		t.Fatalf("got %v, want the not-tenant-owned refusal", err)
	}
}

func TestConfigPushOnAStoreNoTraitHostsFails(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordConfigPushFixture(t, ", tenant_owned: true", "config_push: true")
	if err := os.Remove(filepath.Join(dir, "query.proto")); err != nil {
		t.Fatal(err)
	}
	err := AppendRecordMapServiceToProtos(dir, dir, "ident")
	if err == nil || !strings.Contains(err.Error(), "no (spec.trait) hosts its record plane") {
		t.Fatalf("got %v, want the no-plane refusal", err)
	}
}

func TestConfigPushWriterAudience(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	for _, tc := range []struct {
		name, options  string
		writers, apply []string
	}{
		{"legacy", "config_push: true", []string{"reader"}, []string{"identity", "reader"}},
		{"named", `config_push: true, config_push_writers: {auth_services: ["seed.job", "skipper"]}`,
			[]string{`seed\.job`, "skipper"}, []string{"identity", "reader", `seed\.job`, "skipper"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := recordConfigPushFixture(t, ", tenant_owned: true", tc.options)
			if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
				t.Fatal(err)
			}
			dp, err := parser.NewDescriptorParser(dir)
			if err != nil {
				t.Fatal(err)
			}
			plane, err := dp.ConvertToProtoInfo("query.proto")
			if err != nil {
				t.Fatal(err)
			}
			want := map[string][]string{
				"PutTenantSliceRecord": tc.writers, "InsertIfAbsentTenantSliceRecord": tc.writers,
				"ReplaceIfUnchangedTenantSliceRecord": tc.writers, "DeleteTenantSliceRecord": tc.writers,
				"GetTenantSliceRecord": {"reader"}, "WatchTenantSliceRecordChanges": {"reader"},
				"PutXidRow": {"identity"}, "InsertIfAbsentLinkRow": {"reader"}, "Apply": tc.apply,
			}
			for _, svc := range plane.Services {
				for _, m := range svc.Methods {
					expected, checked := want[m.Name]
					if svc.Name == "RecordMap" && checked {
						if !slices.Equal(m.AuthServices, expected) || m.RouteField == nil || m.RouteField.Field != "target_tenant" || m.AnyTenant {
							t.Errorf("%s: audience %q, route %+v, any_tenant %v", m.Name, m.AuthServices, m.RouteField, m.AnyTenant)
						}
						delete(want, m.Name)
					} else if slices.Contains(m.AuthServices, "skipper") || (svc.Name == "RecordQuery" && strings.Contains(m.Name, "TenantSliceRecord")) {
						t.Errorf("unexpected grant or slice RPC on %s.%s", svc.Name, m.Name)
					}
				}
			}
			if len(want) != 0 {
				t.Errorf("missing RecordMap RPCs: %v", want)
			}
		})
	}
}

func TestConfigPushWriterDeclarationRejected(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	for _, tc := range []struct{ options, want string }{
		{`config_push: true, config_push_writers: []`, "store.proto"},
		{`config_push: true, config_push_writers: {}`, "declares no auth_services"},
		{`config_push: true, config_push_writers: {auth_services: []}`, "declares no auth_services"},
		{`config_push_writers: {auth_services: ["seed"]}`, "requires config_push"},
		{`config_push: true, config_push_writers: {auth_services: ["*"]}`, "named service"},
		{`config_push: true, config_push_writers: {auth_services: ["seed.*"]}`, "named service"},
		{`config_push: true, config_push_writers: {auth_services: [""]}`, "named service"},
	} {
		dir := recordConfigPushFixture(t, ", tenant_owned: true", tc.options)
		err := AppendRecordMapServiceToProtos(dir, dir, "ident")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.options, err, tc.want)
		}
	}
}

func TestConfigPushWriterWithoutServiceFails(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordConfigPushFixture(t, ", tenant_owned: true", "config_push: true")
	writeProto(t, dir, "unbound.proto", `syntax = "proto3";
package store;
import "sys/spec.proto";
option (spec.record_store) = {config_push: true, config_push_writers: {auth_services: ["seed"]}};
`)
	err := AppendRecordMapServiceToProtos(dir, dir, "ident")
	if err == nil || !strings.Contains(err.Error(), "unbound.proto") || !strings.Contains(err.Error(), "(spec.service)") {
		t.Fatalf("got %v, want unbound writer declaration to require (spec.service)", err)
	}
}
