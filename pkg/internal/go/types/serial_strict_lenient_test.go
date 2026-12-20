// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// TestCheckJSONStrictReadsAsFromJSON pins the strict REST decode (tacplus#1275)
// to the lenient decode's reading (AP-21, tacplus#1295): CheckJSONStrict
// accepts exactly the keys FromJSON reads, the lowerCamelCase JSON name
// included, reads the body through the same JSONCanonical and helper struct,
// and fails where that decode fails, with no protojson fallback and no rule of
// its own for an enum value, which FromJSON refuses itself.
func TestCheckJSONStrictReadsAsFromJSON(t *testing.T) {
	msg := model.Message{Name: "Probe", Fields: []model.Field{
		{Name: "max_count", Type: "int32"},
		{Name: "title", Type: "string", JsonKey: "heading"},
		{Name: "note", Type: "string", JsonAliases: []string{"memo"}},
		{Name: "shade", Type: "Shade", IsEnum: true},
		{Name: "tag", Type: "Tag", IsMessage: true},
	}}
	var b strings.Builder
	if err := generateMessageSerial(&b, msg); err != nil {
		t.Fatal(err)
	}
	got := b.String()
	strict := got[strings.Index(got, "func ProbeCheckJSONStrict("):]
	strict = strict[:strings.Index(strict, "\nfunc ")]
	for _, want := range []string{
		`case "max_count", "maxCount", "heading", "title", "note", "memo", "shade", "tag":`,
		"canonical, err := probeJSONCanonical(data)",
		"if err := json.Unmarshal(canonical, &raw); err != nil {\nreturn err\n}",
		`if len(raw.Tag) > 0 && string(raw.Tag) != "null" {`,
	} {
		if !strings.Contains(strict, want) {
			t.Errorf("CheckJSONStrict lacks %q:\n%s", want, strict)
		}
	}
	for _, gone := range []string{"protojson", "DisallowUnknownFields", "ParseShade", "unknown enum value"} {
		if strings.Contains(strict, gone) {
			t.Errorf("CheckJSONStrict reads the body its own way (%q):\n%s", gone, strict)
		}
	}
	if !strings.Contains(got, "canonical, err := probeJSONCanonical(data)\nif err != nil {\nreturn nil, err\n}") {
		t.Errorf("FromJSON does not read the body through probeJSONCanonical:\n%s", got)
	}
}

// TestCheckJSONStrictKeySwitchAndBoolKeys pins two details of the strict key
// checks: a key two fields share (one's lowerCamelCase, another's json_key) is
// one case of the key switch, which Go refuses twice, and a bool map key is
// true or false only, as FromJSON reads one (strconv.ParseBool reads 1 and t).
func TestCheckJSONStrictKeySwitchAndBoolKeys(t *testing.T) {
	msg := model.Message{Name: "Probe", Fields: []model.Field{
		{Name: "a_b", Type: "string"},
		{Name: "x", Type: "string", JsonKey: "aB"},
		{Name: "flags", Type: "map<bool, string>", IsMap: true, MapKeyType: "bool", MapValueType: "string"},
	}}
	if got := computeStrictKeyCheck(msg); !strings.Contains(got, `case "a_b", "aB", "x", "flags":`) {
		t.Errorf("the key switch must name each key once:\n%s", got)
	}
	got := computeStrictMapKeyCheck(msg.Fields[2], "flags")
	if strings.Contains(got, "ParseBool") || !strings.Contains(got, `case "true":`) {
		t.Errorf("the bool map key check must take true or false only:\n%s", got)
	}
}
