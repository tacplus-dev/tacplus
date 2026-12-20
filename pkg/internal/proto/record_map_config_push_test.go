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

// The configured service SliceWriter is declared after this other service.
service AnotherWriter {
  option (spec.service_c2s) = {auth_entitled_users: true};
}
service /* keep the parsed declaration */ SliceWriter {
  option (spec.service_c2s) = {auth_entitled_users: true}; // }
	} // end of writer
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
	dir := recordConfigPushFixture(t, ", tenant_owned: true", "config_push: true")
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
		"PutTenantSliceRecord": {"reader"}, "InsertIfAbsentTenantSliceRecord": {"reader"},
		"ReplaceIfUnchangedTenantSliceRecord": {"reader"}, "DeleteTenantSliceRecord": {"reader"},
		"GetTenantSliceRecord": {"reader"}, "WatchTenantSliceRecordChanges": {"reader"},
		"PutXidRow": {"identity"}, "InsertIfAbsentLinkRow": {"reader"}, "Apply": {"identity", "reader"},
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
}

func TestConfigPushWriterDeclarationRejected(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	for _, tc := range []struct{ options, want string }{
		{`config_push: true, config_push_writers: []`, "store.proto"},
		{`config_push: true, config_push_writers: {}`, "requires c2s_service"},
		{`config_push: true, config_push_writers: {auth_services: []}`, "auth_services"},
		{`config_push: true, config_push_writers: {auth_services: ["seed"]}`, "auth_services"},
		{`config_push_writers: {c2s_service: "store.SliceWriter"}`, "requires config_push"},
		{`config_push: true, config_push_writers: {c2s_service: "store.Missing"}`, "not found"},
		{`config_push: true, config_push_writers: {c2s_service: "store.StratumApi"}`, "entitled C2S"},
		{`config_push: true, config_push_writers: {c2s_service: "store.SliceWriter", auth_actors: ["*"]}`, "named delegate"},
		{`config_push: true, config_push_writers: {c2s_service: "store.SliceWriter", auth_actors: ["seed.*"]}`, "named delegate"},
		{`config_push: true, config_push_writers: {c2s_service: "store.SliceWriter", auth_actors: [""]}`, "named delegate"},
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
option (spec.record_store) = {config_push: true, config_push_writers: {c2s_service: "store.SliceWriter"}};
`)
	err := AppendRecordMapServiceToProtos(dir, dir, "ident")
	if err == nil || !strings.Contains(err.Error(), "unbound.proto") || !strings.Contains(err.Error(), "(spec.service)") {
		t.Fatalf("got %v, want refusal of the unbound writer declaration", err)
	}
}

func TestConfigPushCredentialWriter(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir := recordConfigPushFixture(t, ", tenant_owned: true", `config_push: true, config_push_writers: {c2s_service: "store.SliceWriter", auth_actors: ["skipper"]}`)
	if _, err := AppendClientRPCsToProtos(dir, dir); err != nil {
		t.Fatal(err)
	}
	if err := AppendRecordMapServiceToProtos(dir, dir, "ident"); err != nil {
		t.Fatal(err)
	}
	dp, err := parser.NewDescriptorParser(dir)
	if err != nil {
		t.Fatal(err)
	}
	store, err := dp.GetFileDescriptor("store.proto")
	if err != nil {
		t.Fatal(err)
	}
	writer := findService(t, store, "SliceWriter")
	if !writer.AuthEntitledUsers || writer.HasMcpRpcs || len(writer.Methods) != 4 {
		t.Fatalf("writer methods %v", writer.Methods)
	}
	keys := map[string]string{"CreateTenantSliceRecord": "item.slice_field", "UpdateTenantSliceRecord": "item.slice_field", "DeleteTenantSliceRecord": "slice_field", "GetTenantSliceRecord": "slice_field"}
	for _, m := range writer.Methods {
		key, ok := keys[m.Name]
		floor := "DURABILITY_LOCAL"
		if m.Name == "GetTenantSliceRecord" {
			floor = "DURABILITY_UNSPECIFIED" // a read: no durability floor
		}
		if !ok || m.RecordEntry == nil || m.RecordEntry.Record != "configpush.TenantSliceRecord" || strings.Join(m.RecordEntry.KeyPath, ".") != key || m.RecordEntry.Durability.String() != floor || len(m.AuthServices) != 0 || !slices.Equal(m.AuthActors, []string{"skipper"}) || m.RouteField == nil || m.RouteField.Field != "target_tenant" || m.AnyTenant || !m.TenantExplicitGrant {
			t.Errorf("incorrect binding or writer policy for %s", m.Name)
		}
		delete(keys, m.Name)
	}
	// tacplus#1275: an update or delete must name the revision it was made
	// against (assert_gt 0, so an unset one is refused before the handler), and
	// the read returns it.
	configpush, err := dp.GetFileDescriptor("sys/configpush.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"UpdateTenantSliceRecordRequest", "DeleteTenantSliceRecordRequest"} {
		f := findField(t, configpush, name, "expected_revision")
		if f.Number != 3 || f.Type != "int64" || f.IsRepeated || f.Annotations["assert_gt"].IntValue != 0 || !hasAnnotation(f, "assert_gt") {
			t.Errorf("%s.expected_revision must be a required int64 (field 3, assert_gt 0), got %+v", name, f)
		}
	}
	if f := findField(t, configpush, "GetTenantSliceRecordResponse", "revision"); f.Type != "int64" || !hasAnnotation(f, "assert_gt") {
		t.Errorf("GetTenantSliceRecordResponse must return the revision, got %+v", f)
	}
	if len(keys) != 0 || len(findService(t, store, "AnotherWriter").Methods) != 0 {
		t.Fatal("writes must be on the declared writer alone")
	}
	// The catalog initially scans before generated imports can be resolved.
	// It must attribute the same operations to the same service as protoc.
	catalog, err := scanServiceRPCs(dir, []GrpcConfigEntry{{ServiceName: "store", FieldID: 1}}, &ServiceRegistry{})
	if err != nil {
		t.Fatal(err)
	}
	var grants []string
	for _, service := range catalog {
		if service.GrpcName == "store" {
			grants = service.GrantTokens
		}
	}
	expected := []string{"STORE_SLICE_WRITER_CREATE_TENANT_SLICE_RECORD", "STORE_SLICE_WRITER_UPDATE_TENANT_SLICE_RECORD", "STORE_SLICE_WRITER_DELETE_TENANT_SLICE_RECORD", "STORE_SLICE_WRITER_GET_TENANT_SLICE_RECORD"}
	if !slices.Equal(grants, expected) {
		t.Errorf("writer grant catalog = %v, want %v", grants, expected)
	}
	query, err := dp.GetFileDescriptor("query.proto")
	if err != nil {
		t.Fatal(err)
	}
	for _, svc := range query.Services {
		for _, m := range svc.Methods {
			if m.RecordEntry != nil && m.RecordEntry.Record == "configpush.TenantSliceRecord" && m.RecordEntry.Durability != 0 {
				t.Errorf("%s.%s still writes the slice", svc.Name, m.Name)
			}
			for _, op := range m.RecordApplyOps {
				if op.Record == "configpush.TenantSliceRecord" {
					t.Errorf("peer Apply still accepts %s", op.RPC)
				}
			}
			if len(m.AuthActors) != 0 {
				t.Errorf("writer delegation leaked onto %s", m.Name)
			}
		}
	}
}

func TestConfigPushRetiredRecordOpBlock(t *testing.T) {
	slice := tenantSliceRecordType
	slice.clientWrites = true
	row := recordType{pkg: "fleet", typeName: "Row", key: "id", keyType: "string", durability: "DURABILITY_LOCAL"}
	out, err := recordWriteMessages(traitPlane{}, []recordType{slice, row})
	if err != nil || !strings.Contains(out, "reserved 40770944 to 40770951;") {
		t.Fatalf("retired slice operations must retain their whole eight-number block, err %v", err)
	}
	// This full name hashes to the same block as configpush.TenantSliceRecord.
	row.typeName = "RowdPaWK"
	for _, records := range [][]recordType{{slice, row}, {row, slice}} {
		if _, err := recordWriteMessages(traitPlane{}, records); err == nil || !strings.Contains(err.Error(), "same RecordOp field-number block") {
			t.Fatalf("expected the colliding block to be rejected, got %v", err)
		}
	}
}

func findField(t *testing.T, fd *parser.FileDescriptor, message, field string) parser.FieldDescriptor {
	t.Helper()
	for _, m := range fd.Messages {
		if m.Name != message {
			continue
		}
		for _, f := range m.Fields {
			if f.Name == field {
				return f
			}
		}
	}
	t.Fatalf("%s has no %s.%s", fd.Package, message, field)
	return parser.FieldDescriptor{}
}

func hasAnnotation(f parser.FieldDescriptor, name string) bool {
	_, ok := f.Annotations[name]
	return ok
}
