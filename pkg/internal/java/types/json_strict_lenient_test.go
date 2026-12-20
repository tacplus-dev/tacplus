// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// TestJavaCheckJsonStrictReadsAsFromJson pins the strict REST decode
// (tacplus#1275) to the lenient decode's reading (AP-21, tacplus#1295):
// <msg>CheckJsonStrict parses the body with jsonReadObject, as <msg>FromJson
// does, never with Gson's lenient fromJson; accepts exactly the keys FromJson
// looks up (a json_key field is not read under its camelCase name); and holds
// no scalar grammar of its own, which FromJson applies itself.
func TestJavaCheckJsonStrictReadsAsFromJson(t *testing.T) {
	msg := model.Message{Name: "Probe", Fields: []model.Field{
		{Name: "max_count", Type: "int32"},
		{Name: "page_title", Type: "string", JsonKey: "heading"},
		{Name: "note", Type: "string", JsonAliases: []string{"memo"}},
		{Name: "tag", Type: "Tag", IsMessage: true},
	}}
	var b strings.Builder
	writeJsonStrict(&b, msg, "Outer.Probe", "probe", map[string]string{}, "Utils")
	got := b.String()
	for _, want := range []string{
		"JsonObject obj = jsonReadObject(json);",
		"case \"maxCount\":\ncase \"max_count\":\ncase \"heading\":\ncase \"page_title\":\ncase \"note\":\ncase \"memo\":\ncase \"tag\":\nbreak;",
		"tagCheckJsonStrict(el.toString());",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("CheckJsonStrict lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"fromJson(json", `"pageTitle"`, "not a valid int32", "BigDecimal", "JsonFormat"} {
		if strings.Contains(got, gone) {
			t.Errorf("CheckJsonStrict reads the body its own way (%q):\n%s", gone, got)
		}
	}
}

// TestJavaFromJsonWellKnownRefusesAnUndeclaredKey pins what the strict decode
// leaves to <msg>FromJson for a well-known type: FromJson reads one with
// JsonFormat's parser, which refuses an undeclared key (google.protobuf.Empty's
// {"bogus":1}, "Cannot find field"), so <msg>FromJsonStrict refuses it too.
// ignoringUnknownFields() there would let an undeclared key through the strict
// REST decode (tacplus#1275).
func TestJavaFromJsonWellKnownRefusesAnUndeclaredKey(t *testing.T) {
	for _, field := range []model.Field{
		{Name: "nothing", Type: "Empty", TypePackage: "emptypb", IsMessage: true},
		{Name: "nothings", Type: "Empty", TypePackage: "emptypb", IsMessage: true, IsRepeated: true},
		{Name: "nothing_by_key", Type: "map<string, Empty>", IsMap: true, MapKeyType: "string", MapValueType: "Empty", MapValueTypePackage: "emptypb", MapValueIsMessage: true},
		{Name: "pick", Type: "Empty", TypePackage: "emptypb", IsMessage: true, IsOneOf: true, OneOfName: "choice"},
	} {
		var b strings.Builder
		writeFromJsonFieldAssignment(&b, field, "Outer.Probe", map[string]string{})
		got := b.String()
		if !strings.Contains(got, "JsonFormat.parser().merge(") || strings.Contains(got, "ignoringUnknownFields") {
			t.Errorf("%s: FromJson must read a well-known type with JsonFormat's parser, unknown fields refused:\n%s", field.Name, got)
		}
	}
}
