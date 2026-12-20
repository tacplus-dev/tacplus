// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// TestFromJSONPropagatesFieldErrors pins AP-21 (tacplus#1295) for Go: the
// generated FromJSON skipped an enum it could not parse ("Skip invalid enum
// values"), kept a message or map value only `if err == nil`, passed over a map
// key that did not parse with `continue`, and read a JSON null element of a
// repeated scalar or scalar map as the zero value, so the rest of the message
// came back as if whole. Every field kind now returns the error. The
// cross-language behaviour is json_decode_cases.json in the current-generation
// gate.
func TestFromJSONPropagatesFieldErrors(t *testing.T) {
	fields := []model.Field{
		{Name: "shade", Type: "Shade", IsEnum: true},
		{Name: "maybe_shade", Type: "Shade", IsEnum: true, IsOptional: true},
		{Name: "shades", Type: "Shade", IsEnum: true, IsRepeated: true},
		{Name: "tag", Type: "Tag", IsMessage: true},
		{Name: "maybe_tag", Type: "Tag", IsMessage: true, IsOptional: true},
		{Name: "tags", Type: "Tag", IsMessage: true, IsRepeated: true},
		{Name: "created_at", Type: "Timestamp", TypePackage: "timestamppb", IsMessage: true},
		{Name: "seen_at", Type: "Timestamp", TypePackage: "timestamppb", IsMessage: true, IsRepeated: true},
		{Name: "pick", Type: "Shade", IsEnum: true, IsOneOf: true, OneOfName: "choice"},
		{Name: "picked", Type: "Tag", IsMessage: true, IsOneOf: true, OneOfName: "choice"},
		{Name: "until_at", Type: "Timestamp", TypePackage: "timestamppb", IsMessage: true, IsOneOf: true, OneOfName: "until"},
		{Name: "tag_map", Type: "map<string, Tag>", IsMap: true, MapKeyType: "string", MapValueType: "Tag", MapValueIsMessage: true},
		{Name: "tag_by_id", Type: "map<int64, Tag>", IsMap: true, MapKeyType: "int64", MapValueType: "Tag", MapValueIsMessage: true},
		{Name: "shade_map", Type: "map<string, Shade>", IsMap: true, MapKeyType: "string", MapValueType: "Shade", MapValueIsEnum: true},
		{Name: "shade_by_id", Type: "map<uint32, Shade>", IsMap: true, MapKeyType: "uint32", MapValueType: "Shade", MapValueIsEnum: true},
		{Name: "labels", Type: "string", IsRepeated: true},
		{Name: "counts", Type: "map<int32, int32>", IsMap: true, MapKeyType: "int32", MapValueType: "int32"},
	}
	for _, f := range fields {
		got := computeFromJSONAssignment("Probe", f, toGoFieldName(f.Name))
		for _, drop := range []string{"Skip invalid", "err == nil", "decodeErr == nil", "continue", "= nil\n}"} {
			if strings.Contains(got, drop) {
				t.Errorf("FromJSON of %s drops what it cannot decode (%q):\n%s", f.Name, drop, got)
			}
		}
		if !strings.Contains(got, "return nil, ") {
			t.Errorf("FromJSON of %s never returns an error:\n%s", f.Name, got)
		}
	}
}

// TestFromJSONWellKnownMapNullGoesToProtojson pins the Go side of a JSON null
// map value of a well-known type (tacplus#1295): FromJSON hands it to
// protojson, with no null check of its own, and protojson fails a Timestamp,
// Duration or wrapper null and keeps a google.protobuf.Value null as
// NULL_VALUE. Java (WellKnownJsonTest) and Rust (wkt_json_test) are held to the
// same in the wkt fixture; Go is not there, since its generated helpers do not
// compile a map-valued well-known type yet (#1155).
func TestFromJSONWellKnownMapNullGoesToProtojson(t *testing.T) {
	for _, f := range []model.Field{
		{Name: "stamps", Type: "map<string, Timestamp>", IsMap: true, MapKeyType: "string", MapValueType: "Timestamp", MapValueTypePackage: "timestamppb", MapValueIsMessage: true},
		{Name: "values", Type: "map<string, Value>", IsMap: true, MapKeyType: "string", MapValueType: "Value", MapValueTypePackage: "structpb", MapValueIsMessage: true},
	} {
		got := computeFromJSONAssignment("Probe", f, toGoFieldName(f.Name))
		if strings.Contains(got, `"null"`) || !strings.Contains(got, "jsonWellKnown(v, parsed)") {
			t.Errorf("FromJSON of %s does not hand a null map value to protojson:\n%s", f.Name, got)
		}
	}

	for _, m := range []proto.Message{&timestamppb.Timestamp{}, &durationpb.Duration{}, &wrapperspb.Int64Value{}} {
		if err := protojson.Unmarshal([]byte("null"), m); err == nil {
			t.Errorf("protojson read a null %T", m)
		}
	}
	v := &structpb.Value{}
	if err := protojson.Unmarshal([]byte("null"), v); err != nil {
		t.Errorf("protojson refused a null Value: %v", err)
	} else if _, ok := v.Kind.(*structpb.Value_NullValue); !ok {
		t.Errorf("protojson read a null Value as %v, not NULL_VALUE", v)
	}
}

// TestFromJSONReadsIntegerStringsWithoutProtojson pins the Go side of AP-21's
// shared contract for an integer written as a string, as Rust writes an int64
// (tacplus#1295): FromJSON once fell back to protojson.Unmarshal when its
// helper struct did not unmarshal, and protojson read enums by proto name and
// number only and refused unknown keys. The helper struct now holds each
// integer and float in a json<Type> that reads either form, so FromJSON has no
// fallback; and a top-level JSON null fails rather than reading as empty.
func TestFromJSONReadsIntegerStringsWithoutProtojson(t *testing.T) {
	msg := model.Message{Name: "Probe", Fields: []model.Field{
		{Name: "count", Type: "int64"},
		{Name: "maybe", Type: "uint64", IsOptional: true},
		{Name: "sizes", Type: "uint32", IsRepeated: true},
		{Name: "counts", Type: "map<string, int32>", IsMap: true, MapKeyType: "string", MapValueType: "int32"},
		{Name: "picked", Type: "float", IsOneOf: true, OneOfName: "choice"},
		{Name: "shade", Type: "Shade", IsEnum: true},
	}}
	var b strings.Builder
	if err := generateMessageSerial(&b, msg); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	for _, want := range []string{
		"Count jsonInt64 `", "Maybe *jsonUint64 `", "Sizes []*jsonUint32 `", "Counts map[string]*jsonInt32 `", "Picked *jsonFloat32 `",
		"result.Count = int64(raw.Count)", "result.Maybe = (*uint64)(raw.Maybe)", "Count: jsonInt64(v.Count),",
		`if string(bytes.TrimSpace(data)) == "null" {`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("generated serialization lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"protojson.Unmarshal(data", "jsonEnumsDeclared"} {
		if strings.Contains(got, gone) {
			t.Errorf("generated FromJSON still falls back to protojson (%q):\n%s", gone, got)
		}
	}
}

// TestFromJSONBoolMapKeyIsTrueOrFalse pins a bool map key to true or false, as
// Java and Rust read one: strconv.ParseBool also read 1, t and TRUE.
func TestFromJSONBoolMapKeyIsTrueOrFalse(t *testing.T) {
	got := computeFromJSONAssignment("Probe", model.Field{Name: "shade_by_flag", Type: "map<bool, Shade>", IsMap: true, MapKeyType: "bool", MapValueType: "Shade", MapValueIsEnum: true}, "ShadeByFlag")
	if strings.Contains(got, "ParseBool") || !strings.Contains(got, `case "true":`) {
		t.Errorf("FromJSON of a bool map key is not true or false only:\n%s", got)
	}
}
