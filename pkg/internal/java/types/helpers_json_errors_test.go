// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// TestJSONHelpersPropagateFieldErrors pins AP-21 (tacplus#1295): the generated
// FromJson and ToJson wrapped each enum, message and map element in an empty
// catch, so an element that failed was dropped and the rest of the message
// returned as if whole. A field's code now holds no catch of its own: a failure
// reaches the method's handler and comes out as a ProtoException, as the scalar
// fields' always did, for singular and repeated fields alike.
func TestJSONHelpersPropagateFieldErrors(t *testing.T) {
	fields := []model.Field{
		{Name: "shade", Type: "Shade", IsEnum: true},
		{Name: "shades", Type: "Shade", IsEnum: true, IsRepeated: true},
		{Name: "tag", Type: "Tag", IsMessage: true},
		{Name: "tags", Type: "Tag", IsMessage: true, IsRepeated: true},
		{Name: "created_at", Type: "Timestamp", TypePackage: "google.protobuf", IsMessage: true},
		{Name: "seen_at", Type: "Timestamp", TypePackage: "google.protobuf", IsMessage: true, IsRepeated: true},
		{Name: "pick", Type: "Shade", IsEnum: true, IsOneOf: true, OneOfName: "choice"},
		{Name: "picked", Type: "Tag", IsMessage: true, IsOneOf: true, OneOfName: "choice"},
		{Name: "until_at", Type: "Timestamp", TypePackage: "google.protobuf", IsMessage: true, IsOneOf: true, OneOfName: "until"},
		{Name: "tag_map", Type: "map<string, Tag>", IsMap: true, MapKeyType: "string", MapValueType: "Tag", MapValueIsMessage: true},
		{Name: "shade_map", Type: "map<string, Shade>", IsMap: true, MapKeyType: "string", MapValueType: "Shade", MapValueIsEnum: true},
		{Name: "stamps", Type: "map<string, Timestamp>", IsMap: true, MapKeyType: "string", MapValueType: "Timestamp", MapValueTypePackage: "google.protobuf", MapValueIsMessage: true},
	}
	for _, f := range fields {
		var from, to strings.Builder
		writeFromJsonFieldAssignment(&from, f, "Probe.Msg", nil)
		writeToJsonFieldAssignment(&to, f, "Probe.Msg", nil)
		if strings.Contains(from.String(), "catch") {
			t.Errorf("FromJson of %s catches its own errors, so a bad element is dropped:\n%s", f.Name, from.String())
		}
		if strings.Contains(to.String(), "catch") {
			t.Errorf("ToJson of %s catches its own errors, so a value that fails is dropped:\n%s", f.Name, to.String())
		}
	}
}
