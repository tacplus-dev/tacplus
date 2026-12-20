// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// TestRustJsonSpellingsCoverEveryTwoKeyFieldAndOneof pins the strict REST
// decode's spelling check (tacplus#1275) to what the lenient normalizer would
// drop (AP-21, tacplus#1295): it removes a JSON null field and renames an
// alias, so a field read under its JSON name and its proto name, and a oneof's
// members, are checked, as a field with json_aliases is, before it runs.
func TestRustJsonSpellingsCoverEveryTwoKeyFieldAndOneof(t *testing.T) {
	msg := model.Message{Name: "Probe", Fields: []model.Field{
		{Name: "owner", Type: "string"},
		{Name: "max_count", Type: "int32"},
		{Name: "note", Type: "string", JsonAliases: []string{"memo"}},
		{Name: "by_name", Type: "string", IsOneOf: true, OneOfName: "pick"},
		{Name: "by_id", Type: "int32", IsOneOf: true, OneOfName: "pick"},
	}}
	var keys []string
	for _, s := range rustJsonSpellings(msg) {
		keys = append(keys, s.Keys)
	}
	want := []string{
		`["maxCount", "max_count"]`,
		`["note", "memo"]`,
		`["byName", "by_name"]`,
		`["byId", "by_id"]`,
		`["byName", "by_name", "byId", "by_id"]`,
	}
	if len(keys) != len(want) {
		t.Fatalf("spellings %q, want %q", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("spellings %q, want %q", keys, want)
		}
	}
}
