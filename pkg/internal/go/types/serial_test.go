// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

func TestMessageJSONAssignments(t *testing.T) {
	for _, tc := range []struct {
		name     string
		field    model.Field
		wantTo   string
		wantFrom []string
		avoid    []string
	}{
		{
			name:     "RepeatedTimestamp",
			field:    model.Field{IsRepeated: true, IsMessage: true, Type: "Timestamp", TypePackage: "timestamppb"},
			wantTo:   "protojson.Marshal(item)",
			wantFrom: []string{"parsed := &timestamppb.Timestamp{}", "protojson.Unmarshal(itemJSON, parsed)", "append(result.Values, parsed)"},
			avoid:    []string{"TimestampToJSON", "TimestampFromJSON"},
		},
		{
			name:     "MapStringDuration",
			field:    model.Field{IsMap: true, MapKeyType: "string", MapValueIsMessage: true, MapValueType: "Duration", MapValueTypePackage: "durationpb"},
			wantTo:   "protojson.Marshal(item)",
			wantFrom: []string{"parsed := &durationpb.Duration{}", "protojson.Unmarshal(v, parsed)", "result.Values[mapKey] = parsed"},
			avoid:    []string{"DurationToJSON", "DurationFromJSON"},
		},
		{
			name:     "RepeatedCrossPackageMessage",
			field:    model.Field{IsRepeated: true, IsMessage: true, Type: "Entry", TypePackage: "catalog_pb"},
			wantTo:   "catalog_pb.EntryToJSON(item)",
			wantFrom: []string{"catalog_pb.EntryFromJSON(itemJSON)"},
			avoid:    []string{"protojson."},
		},
		{
			name:     "MapStringCrossPackageMessage",
			field:    model.Field{IsMap: true, MapKeyType: "string", MapValueIsMessage: true, MapValueType: "Entry", MapValueTypePackage: "catalog_pb"},
			wantTo:   "catalog_pb.EntryToJSON(item)",
			wantFrom: []string{"catalog_pb.EntryFromJSON(v)"},
			avoid:    []string{"protojson."},
		},
		{
			name:     "SingularFieldMask",
			field:    model.Field{IsMessage: true, Type: "FieldMask", TypePackage: "fieldmaskpb"},
			wantTo:   "protojson.Marshal(v.Values)",
			wantFrom: []string{"result.Values = &fieldmaskpb.FieldMask{}", "protojson.Unmarshal(raw.Values, result.Values)"},
			avoid:    []string{"FieldMaskToJSON", "FieldMaskFromJSON"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			to := computeToJSONAssignment("Example", tc.field, "Values")
			from := computeFromJSONAssignment("Example", tc.field, "Values")
			if !strings.Contains(to, tc.wantTo) {
				t.Errorf("ToJSON missing %q:\n%s", tc.wantTo, to)
			}
			for _, want := range tc.wantFrom {
				if !strings.Contains(from, want) {
					t.Errorf("FromJSON missing %q:\n%s", want, from)
				}
			}
			for _, unwanted := range tc.avoid {
				if strings.Contains(to, unwanted) || strings.Contains(from, unwanted) {
					t.Errorf("unexpected %q in JSON assignments:\n%s\n%s", unwanted, to, from)
				}
			}
		})
	}
}
