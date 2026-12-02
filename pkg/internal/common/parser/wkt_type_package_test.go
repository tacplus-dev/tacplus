// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package parser

import "testing"

// A google.protobuf well-known type's field carries the Go package of its file
// (timestamppb, durationpb, wrapperspb, structpb...), the name every generator's
// well-known-type check (isWellKnownTypePackage) matches on. tacplus#1060: a
// wrapper got its own type's name (Int64Value -> int64valuepb) and a map value
// the bare "protobuf", so no generator saw either as a well-known type: Java
// called an int64ValueFromJson and a timestampFromJson that do not exist.
func TestWellKnownTypePackage(t *testing.T) {
	skipIfNoProtoc(t)

	dir := t.TempDir()
	content := `syntax = "proto3";

package wkt;

import "google/protobuf/duration.proto";
import "google/protobuf/struct.proto";
import "google/protobuf/timestamp.proto";
import "google/protobuf/wrappers.proto";

message Probe {
  google.protobuf.Timestamp created_at = 1;
  google.protobuf.Duration ttl = 2;
  google.protobuf.Int64Value limit = 3;
  repeated google.protobuf.StringValue labels = 4;
  google.protobuf.Value value = 5;
  google.protobuf.ListValue list = 6;
  google.protobuf.Struct doc = 7;
  map<string, google.protobuf.Timestamp> stamps = 8;
  map<string, google.protobuf.BoolValue> flags = 9;
}
`
	writeTempProtoFile(t, dir, "wkt.proto", content)
	p, err := NewDescriptorParser(dir)
	if err != nil {
		t.Fatalf("NewDescriptorParser: %v", err)
	}
	pf, err := p.ConvertToProtoFile("wkt.proto")
	if err != nil {
		t.Fatalf("ConvertToProtoFile: %v", err)
	}
	if len(pf.Messages) != 1 {
		t.Fatalf("Messages = %d, want 1", len(pf.Messages))
	}
	want := map[string]string{
		"created_at": "timestamppb",
		"ttl":        "durationpb",
		"limit":      "wrapperspb",
		"labels":     "wrapperspb",
		"value":      "structpb",
		"list":       "structpb",
		"doc":        "structpb",
		"stamps":     "timestamppb",
		"flags":      "wrapperspb",
	}
	for _, f := range pf.Messages[0].Fields {
		got := f.TypePackage
		if f.IsMap {
			got = f.MapValueTypePackage
		}
		if got != want[f.Name] {
			t.Errorf("%s: package = %q, want %q", f.Name, got, want[f.Name])
		}
	}
}
