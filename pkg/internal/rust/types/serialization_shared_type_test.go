// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
)

// messageFieldNames lists the fields collectEnumInfo gives a normalizer call.
func messageFieldNames(t *testing.T, msg model.Message, pf model.ProtoFile, all ...model.ProtoFile) []string {
	t.Helper()
	protoByPkg := map[string]model.ProtoFile{pf.Package: pf}
	for _, p := range all {
		protoByPkg[p.Package] = p
	}
	_, fields := collectEnumInfo(msg, pf.Package, protoByPkg, map[string]bool{})
	var names []string
	for _, f := range fields {
		names = append(names, f.FieldName+":"+f.NormalizeFn)
	}
	return names
}

func msgField(name, typ string) model.Field {
	return model.Field{Name: name, Type: typ, IsMessage: true}
}

// tacplus#1059: every message field whose type needs normalization gets its
// call, whatever an earlier field of the message already reached. kernel's
// KernelDiskState lost verifying_keys (repeated jwk.Jwk) because signing_keys
// (SigningKeyRecord, holding a Jwk) was walked first.
func TestCollectEnumInfoSharedSubType(t *testing.T) {
	kind := model.Field{Name: "kty", Type: "KeyType", IsEnum: true}
	jwkPf := model.ProtoFile{Package: "jwk", RelPath: "sys/jwk.proto", Messages: []model.Message{
		{Name: "Jwk", Fields: []model.Field{kind}},
	}}
	jwk := model.Field{Name: "jwk", Type: "Jwk", TypePackage: "jwk", IsMessage: true}
	keys := model.Field{Name: "keys", Type: "Jwk", TypePackage: "jwk", IsMessage: true, IsRepeated: true}
	record := model.Message{Name: "Record", Fields: []model.Field{jwk}}
	m := model.Message{Name: "M", Fields: []model.Field{msgField("record", "Record"), keys}}
	pf := model.ProtoFile{Package: "p", RelPath: "p/p.proto", Messages: []model.Message{record, m}}

	got := strings.Join(messageFieldNames(t, m, pf, jwkPf), ",")
	if want := "record:normalize_record_enums,keys:normalize_jwk_enums"; got != want {
		t.Fatalf("message fields = %q, want %q", got, want)
	}

	var b strings.Builder
	writeSerialization(&b, pf, []model.ProtoFile{pf, jwkPf})
	out := b.String()
	for _, want := range []string{"crate::sys::jwk::normalize_jwk_enums(item);", "crate::sys::jwk::stringify_jwk_enums(item);"} {
		if !strings.Contains(out, want) {
			t.Fatalf("serialization missing %q:\n%s", want, out)
		}
	}
}

// A type reached deeper inside an earlier sibling still gets its own call on
// the later field, and the result does not depend on field order.
func TestCollectEnumInfoTypeReachedInsideEarlierSibling(t *testing.T) {
	c := model.Message{Name: "C", Fields: []model.Field{{Name: "k", Type: "Kind", IsEnum: true}}}
	bMsg := model.Message{Name: "B", Fields: []model.Field{msgField("c", "C")}}
	m := model.Message{Name: "M", Fields: []model.Field{msgField("b", "B"), msgField("c", "C")}}
	rev := model.Message{Name: "M", Fields: []model.Field{msgField("c", "C"), msgField("b", "B")}}
	pf := model.ProtoFile{Package: "p", Messages: []model.Message{c, bMsg, m}}

	if got, want := strings.Join(messageFieldNames(t, m, pf), ","), "b:normalize_b_enums,c:normalize_c_enums"; got != want {
		t.Fatalf("message fields = %q, want %q", got, want)
	}
	if got, want := strings.Join(messageFieldNames(t, rev, pf), ","), "c:normalize_c_enums,b:normalize_b_enums"; got != want {
		t.Fatalf("reordered message fields = %q, want %q", got, want)
	}
}

// A recursive type is normalized at every depth: A's child calls A's own
// normalizer, and a cycle through B reaches the enum B holds.
func TestCollectEnumInfoRecursiveTypes(t *testing.T) {
	a := model.Message{Name: "A", Fields: []model.Field{{Name: "k", Type: "Kind", IsEnum: true}, msgField("child", "A")}}
	// X <-> Y, the enum on Y: X's y and Y's x both need their calls.
	x := model.Message{Name: "X", Fields: []model.Field{msgField("y", "Y")}}
	y := model.Message{Name: "Y", Fields: []model.Field{msgField("x", "X"), {Name: "k", Type: "Kind", IsEnum: true}}}
	// A cycle with no enum or alias on it still reads a JSON null field as
	// unset (tacplus#1295), so it is normalized at every depth too.
	plain := model.Message{Name: "Plain", Fields: []model.Field{{Name: "s", Type: "string"}, msgField("next", "Plain")}}
	// Only a singular google.protobuf.Value, whose null is a value: nothing.
	bare := model.Message{Name: "Bare", Fields: []model.Field{{Name: "v", Type: "Value", TypePackage: "structpb", IsMessage: true}}}
	pf := model.ProtoFile{Package: "p", Messages: []model.Message{a, x, y, plain, bare}}

	var b strings.Builder
	writeSerialization(&b, pf, []model.ProtoFile{pf})
	out := b.String()
	for _, want := range []string{"normalize_a_enums(val);", "stringify_a_enums(val);", "normalize_y_enums(val);", "normalize_x_enums(val);",
		"normalize_plain_enums(val);", `for key in ["s", "s"] { if obj.get(key).is_some_and(|v| v.is_null()) { obj.remove(key); } }`} {
		if !strings.Contains(out, want) {
			t.Errorf("serialization missing %q", want)
		}
	}
	if strings.Contains(out, "normalize_bare_enums") {
		t.Errorf("Bare holds only a google.protobuf.Value, whose null is a value, yet has a normalizer")
	}
}

// tacplus#1295: a map's enum or message values are normalized as a repeated
// field's elements are, so a name Go or Java wrote in a map value reads in
// Rust too. A message holding only an enum-valued map needs a normalizer.
func TestCollectEnumInfoMapValues(t *testing.T) {
	tag := model.Message{Name: "Tag", Fields: []model.Field{{Name: "shade", Type: "Shade", IsEnum: true}}}
	shades := model.Field{Name: "shade_map", Type: "map<string, Shade>", IsMap: true, MapKeyType: "string", MapValueType: "Shade", MapValueIsEnum: true}
	tags := model.Field{Name: "tag_map", Type: "map<string, Tag>", IsMap: true, MapKeyType: "string", MapValueType: "Tag", MapValueIsMessage: true}
	holder := model.Message{Name: "Holder", Fields: []model.Field{shades}}
	m := model.Message{Name: "M", Fields: []model.Field{tags, msgField("holder", "Holder")}}
	pf := model.ProtoFile{Package: "p", RelPath: "p/p.proto", Messages: []model.Message{tag, holder, m}}

	if got, want := strings.Join(messageFieldNames(t, m, pf), ","), "tag_map:normalize_tag_enums,holder:normalize_holder_enums"; got != want {
		t.Fatalf("message fields = %q, want %q", got, want)
	}
	enums, _ := collectEnumInfo(holder, "p", map[string]model.ProtoFile{"p": pf}, map[string]bool{})
	if len(enums) != 1 || !enums[0].IsMap || enums[0].IsRepeated || enums[0].EnumTypeName != "Shade" {
		t.Fatalf("enum map field = %+v, want one map of Shade", enums)
	}

	var b strings.Builder
	writeSerialization(&b, pf, []model.ProtoFile{pf})
	out := b.String()
	for _, want := range []string{"for item in m.values_mut() {\nnormalize_tag_enums(item);", "for item in m.values_mut() {\nif let Some(s) = item.as_str() {\nif let Ok(i) = Shade::parse_json_i32(s) {"} {
		if !strings.Contains(out, want) {
			t.Fatalf("serialization missing %q:\n%s", want, out)
		}
	}
}

// Pigeon's Option message shadows the prelude type in the generated helpers.
func TestSerializationOptionMessage(t *testing.T) {
	pf := model.ProtoFile{Package: "pigeon", Messages: []model.Message{{Name: "Option"}}}
	var b strings.Builder
	writeSerialization(&b, pf, []model.ProtoFile{pf})
	if !strings.Contains(b.String(), "fn json_base64_canonical(s: &str) -> ::std::option::Option<String>") {
		t.Fatal("the base64 helper must qualify Option when the package defines its own Option")
	}
}
