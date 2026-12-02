// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// TestFromJsonWellKnownTypeReadsAnyJsonForm pins tacplus#1060: proto3 JSON
// writes a Timestamp, a Duration and a FieldMask as strings, a wrapper as a
// bare scalar and a ListValue as an array, and Java's own ToJson writes them
// that way (JsonFormat.printer()). FromJson read a well-known type only from a
// JSON object, so it dropped every one of them, singular, repeated and oneof,
// without a word: a Java kernel lost Tenant.created_at on each restart. The
// generated FromJson must hand JsonFormat.parser() the element whatever its
// JSON form (the map-value branch already did).
func TestFromJsonWellKnownTypeReadsAnyJsonForm(t *testing.T) {
	cases := []struct {
		name  string
		field model.Field
	}{
		{"singular", model.Field{Name: "created_at", Type: "Timestamp", TypePackage: "google.protobuf", IsMessage: true}},
		{"repeated", model.Field{Name: "windows", Type: "Duration", TypePackage: "google.protobuf", IsMessage: true, IsRepeated: true}},
		{"oneof", model.Field{Name: "limit", Type: "Int64Value", TypePackage: "google.protobuf", IsMessage: true, IsOneOf: true, OneOfName: "bound"}},
		{"map value", model.Field{Name: "stamps", Type: "map<string, Timestamp>", IsMap: true, MapKeyType: "string", MapValueType: "Timestamp", MapValueTypePackage: "google.protobuf", MapValueIsMessage: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			writeFromJsonFieldAssignment(&b, tc.field, "Probe.Wkt", nil)
			got := b.String()
			if !strings.Contains(got, "JsonFormat.parser().merge(") {
				t.Fatalf("FromJson does not parse %s through JsonFormat:\n%s", tc.field.Name, got)
			}
			// A map is a JSON object itself; its values are what must not be guarded.
			guard := toJavaFieldName(tc.field.Name) + "El.isJsonObject()"
			if tc.field.IsMap {
				guard = "val.isJsonObject()"
			}
			if strings.Contains(got, guard) || strings.Contains(got, "item.isJsonObject()") {
				t.Errorf("FromJson reads %s only from a JSON object, so it drops its string and scalar forms:\n%s", tc.field.Name, got)
			}
		})
	}
}
