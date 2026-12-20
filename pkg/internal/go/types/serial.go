// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/tmplutil"
	"github.com/tacplus-dev/tacplus/templates"
)

// serialTemplateData holds pre-computed data for the serialization template.
type serialTemplateData struct {
	Messages []serialMessageData
}

// serialMessageData holds data for a single message's serialization.
type serialMessageData struct {
	TypeName       string
	LowerTypeName  string
	HelperName     string // lowercase type name for JSON helper struct
	Fields         []serialFieldData
	ToJSONFields   []serialAssignment
	FromJSONFields []serialAssignment
	JSONAliases    []serialAliasEntry // alias→canonical key mappings for FromJSON
	// StrictChecks recurse CheckJSONStrict into each message-typed field, the
	// way FromJSON decodes it, and check the keys of a map whose key is not a
	// string (tacplus#1275).
	StrictChecks []serialAssignment
	// StrictKeyCheck is the start of CheckJSONStrict: the body's keys, matched
	// exactly, and each field and oneof given under at most one of them.
	StrictKeyCheck string
	// JSONKeys maps each key FromJSON reads a field under (its proto name and
	// lowerCamelCase, as Java and Rust read it) to the helper struct's key.
	JSONKeys []serialAliasEntry
}

// serialAliasEntry maps an alias key to the canonical JSON key.
type serialAliasEntry struct {
	Alias     string
	Canonical string
}

// serialFieldData holds a field's type info for the JSON helper struct.
type serialFieldData struct {
	GoFieldName string
	JSONType    string
	JSONTag     string
}

// serialAssignment holds a pre-computed assignment string.
type serialAssignment struct {
	Assignment string
}

// goImportAlias returns the Go import alias for a cross-package type reference.
func goImportAlias(typePackage string) string {
	return typePackage
}

func generateMessageSerial(b *strings.Builder, msg model.Message) error {
	data := buildSerialMessageData(msg)

	typeFS, err := fs.Sub(templates.FS, "go/types")
	if err != nil {
		return err
	}

	funcMap := tmplutil.BaseFuncMap()
	result, err := tmplutil.ExecuteTemplate(typeFS, "serial.go.tmpl", funcMap, serialTemplateData{
		Messages: []serialMessageData{data},
	})
	if err != nil {
		return err
	}

	b.Write(result)
	return nil
}

func buildSerialMessageData(msg model.Message) serialMessageData {
	typeName := msg.Name
	helperName := strings.ToLower(typeName)

	data := serialMessageData{
		TypeName:      typeName,
		LowerTypeName: strings.ToLower(typeName),
		HelperName:    helperName,
	}

	data.FromJSONFields = append(data.FromJSONFields, oneofFromJSONChecks(msg)...)

	// Build JSON helper struct fields, ToJSON assignments, and FromJSON assignments
	keySeen := map[string]bool{}
	for _, field := range msg.Fields {
		goFieldName := toGoFieldName(field.Name)
		jsonTag := field.Name
		if field.JsonKey != "" {
			jsonTag = field.JsonKey
		}
		for _, key := range goOwnJSONKeys(field) {
			if !keySeen[key] {
				keySeen[key] = true
				data.JSONKeys = append(data.JSONKeys, serialAliasEntry{Alias: key, Canonical: jsonTag})
			}
		}

		// JSON helper struct field type
		jsonType := computeJSONFieldType(field)
		data.Fields = append(data.Fields, serialFieldData{
			GoFieldName: goFieldName,
			JSONType:    jsonType,
			JSONTag:     jsonTag,
		})

		// ToJSON assignment
		toJSON := computeToJSONAssignment(typeName, field, goFieldName)
		data.ToJSONFields = append(data.ToJSONFields, serialAssignment{Assignment: toJSON})

		// FromJSON assignment
		fromJSON := computeFromJSONAssignment(typeName, field, goFieldName)
		data.FromJSONFields = append(data.FromJSONFields, serialAssignment{Assignment: fromJSON})
		if check := computeStrictMapKeyCheck(field, jsonTag); check != "" {
			data.StrictChecks = append(data.StrictChecks, serialAssignment{Assignment: check})
		}
		if check := computeStrictCheck(field, goFieldName, jsonTag); check != "" {
			data.StrictChecks = append(data.StrictChecks, serialAssignment{Assignment: check})
		}

		// Collect alias→canonical mappings for FromJSON key normalization
		for _, alias := range field.JsonAliases {
			data.JSONAliases = append(data.JSONAliases, serialAliasEntry{
				Alias:     alias,
				Canonical: jsonTag,
			})
		}
	}
	data.StrictKeyCheck = computeStrictKeyCheck(msg)

	return data
}

// goOwnJSONKeys lists a field's own keys, its JSON name and its proto name, as
// protobuf has them: the JSON name is its (spec.json_key) or lowerCamelCase.
func goOwnJSONKeys(field model.Field) []string {
	if field.JsonKey != "" {
		return []string{field.JsonKey, field.Name}
	}
	return []string{field.Name, strutil.ToLowerCamelCase(field.Name)}
}

// goJSONKeys lists the keys FromJSON reads field from (JSONKeys and
// JSONAliases): its own keys (goOwnJSONKeys), then its json_aliases.
func goJSONKeys(field model.Field) []string {
	var keys []string
	for _, key := range append(goOwnJSONKeys(field), field.JsonAliases...) {
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

// computeStrictKeyCheck renders the key check CheckJSONStrict starts with
// (tacplus#1275). FromJSON leaves out a key it does not read, one in another
// case included, and reads a field, or a oneof, given under two keys when one
// of them is null, so it would decode {"owner":a,"Owner":b} or
// {"note":null,"memo":b} and silently drop a key. The check matches each key
// exactly, as Java and Rust do, and refuses a field, or a oneof, given more
// than once, present even as null.
func computeStrictKeyCheck(msg model.Message) string {
	var accepted []string
	var groups []string
	oneofKeys := map[string][]string{}
	var oneofs []string
	for _, field := range msg.Fields {
		keys := goJSONKeys(field)
		for _, k := range keys {
			if !slices.Contains(accepted, k) {
				accepted = append(accepted, k)
			}
		}
		if len(keys) > 1 {
			groups = append(groups, strictKeyGroup(fmt.Sprintf("duplicate field %q", field.Name), keys))
		}
		if field.IsOneOf {
			if _, ok := oneofKeys[field.OneOfName]; !ok {
				oneofs = append(oneofs, field.OneOfName)
			}
			oneofKeys[field.OneOfName] = append(oneofKeys[field.OneOfName], keys...)
		}
	}
	for _, name := range oneofs {
		if len(oneofKeys[name]) > 1 {
			groups = append(groups, strictKeyGroup(fmt.Sprintf("more than one member of oneof %q", name), oneofKeys[name]))
		}
	}
	var b strings.Builder
	b.WriteString("var keys map[string]json.RawMessage\n")
	b.WriteString("if json.Unmarshal(data, &keys) == nil {\n")
	b.WriteString("for _, k := range slices.Sorted(maps.Keys(keys)) {\n")
	b.WriteString("switch k {\n")
	if len(accepted) > 0 {
		quoted := make([]string, len(accepted))
		for i, k := range accepted {
			quoted[i] = strconv.Quote(k)
		}
		fmt.Fprintf(&b, "case %s:\n", strings.Join(quoted, ", "))
	}
	b.WriteString("default:\n")
	b.WriteString("return fmt.Errorf(\"unknown field %q\", k)\n")
	b.WriteString("}\n")
	b.WriteString("}\n")
	for _, g := range groups {
		b.WriteString(g)
	}
	b.WriteString("}")
	return b.String()
}

// computeStrictMapKeyCheck renders the strict check of a map field's keys
// when the map key is not a string (tacplus#1275): two keys that parse to one
// entry ("1" and "01"), named as a pair, and a key that does not parse.
// FromJSON refuses both itself, a key outside JSON's integer grammar
// (jsonIntegerKey) included (AP-21, tacplus#1295); the check names the pair,
// as Java's does. It runs on the canonical object
// (JSONCanonical), under the field's JSON tag, and in sorted key order, so the
// key it names does not depend on map iteration.
func computeStrictMapKeyCheck(field model.Field, jsonTag string) string {
	if !field.IsMap {
		return ""
	}
	var parse, keyType string
	switch field.MapKeyType {
	case "int32", "sint32", "sfixed32":
		parse, keyType = "strconv.ParseInt(k, 10, 32)", "int64"
	case "int64", "sint64", "sfixed64":
		parse, keyType = "strconv.ParseInt(k, 10, 64)", "int64"
	case "uint32", "fixed32":
		parse, keyType = "strconv.ParseUint(k, 10, 32)", "uint64"
	case "uint64", "fixed64":
		parse, keyType = "strconv.ParseUint(k, 10, 64)", "uint64"
	case "bool":
		// true or false only, as FromJSON reads a bool key: strconv.ParseBool
		// also reads 1, t and TRUE.
		parse, keyType = `func() (bool, error) {
switch k {
case "true":
return true, nil
case "false":
return false, nil
}
return false, strconv.ErrSyntax
}()`, "bool"
	default:
		return ""
	}
	return fmt.Sprintf(`{
var entries struct {
V map[string]json.RawMessage %[1]s
}
_ = json.Unmarshal(canonical, &entries)
seen := map[%[2]s]string{}
for _, k := range slices.Sorted(maps.Keys(entries.V)) {
mapKey, err := %[3]s
if err != nil {
return fmt.Errorf("%[4]s: key %%q is not a valid %[5]s", k)
}
if prev, ok := seen[mapKey]; ok {
return fmt.Errorf("%[4]s: keys %%q and %%q name one entry", prev, k)
}
seen[mapKey] = k
}
}`, "`json:"+strconv.Quote(jsonTag)+"`", keyType, parse, jsonTag, field.MapKeyType)
}

// strictKeyGroup renders the refusal of more than one of keys in the body.
func strictKeyGroup(what string, keys []string) string {
	quoted := make([]string, len(keys))
	for i, k := range keys {
		quoted[i] = strconv.Quote(k)
	}
	return fmt.Sprintf(`if given := slices.DeleteFunc([]string{%s}, func(k string) bool { _, ok := keys[k]; return !ok }); len(given) > 1 {
return fmt.Errorf("%%s: given as %%q", %s, given)
}
`, strings.Join(quoted, ", "), strconv.Quote(what))
}

// oneofFromJSONChecks returns, for each oneof of msg, the generated check that
// fails FromJSON when more than one of its members holds a value, as proto3
// JSON has it: the helper struct holds each member apart, and the last one set
// won (AP-21, tacplus#1295). A JSON null member is absent.
func oneofFromJSONChecks(msg model.Message) []serialAssignment {
	var order []string
	conds := map[string][]string{}
	for _, field := range msg.Fields {
		if !field.IsOneOf {
			continue
		}
		if _, ok := conds[field.OneOfName]; !ok {
			order = append(order, field.OneOfName)
		}
		cond := "raw." + toGoFieldName(field.Name) + " != nil"
		if field.IsMessage || field.IsEnum {
			cond = jsonPresent("raw." + toGoFieldName(field.Name))
		}
		conds[field.OneOfName] = append(conds[field.OneOfName], cond)
	}
	var checks []serialAssignment
	for _, oneof := range order {
		var b strings.Builder
		fmt.Fprintf(&b, "// Oneof %s: at most one member.\n{\nset := 0\n", oneof)
		for _, cond := range conds[oneof] {
			fmt.Fprintf(&b, "if %s {\nset++\n}\n", cond)
		}
		fmt.Fprintf(&b, "if set > 1 {\nreturn nil, protoerrors.NewErrMissingInvalidData(nil, %q)\n}\n}", oneof+": more than one member set")
		checks = append(checks, serialAssignment{Assignment: b.String()})
	}
	return checks
}

// computeJSONFieldType computes the Go type for a JSON helper struct field.
func computeJSONFieldType(field model.Field) string {
	if field.IsMap {
		if field.MapValueIsMessage {
			// Use json.RawMessage values so each entry is serialized via its ToJSON helper.
			// JSON object keys are always strings, so the JSON helper always uses string keys.
			return "map[string]json.RawMessage"
		}
		if field.MapValueIsEnum {
			// Enum map values are a name or a number (enumJSONValue).
			// JSON object keys are always strings, matching the message map pattern.
			return "map[string]json.RawMessage"
		}
		// Pointer values, so a JSON null value is seen and fails (AP-21).
		// String keys, as for message and enum values: encoding/json reads an
		// integer key with a leading + or zeros, and no bool key at all.
		valueType := jsonScalarType(protoTypeToGoType(field.MapValueType))
		return "map[string]*" + valueType
	}

	if field.IsOneOf {
		// Each oneof case gets its own field in the JSON struct.
		if field.IsMessage {
			return "json.RawMessage"
		}
		if field.IsEnum {
			return "json.RawMessage"
		}
		// Scalar oneof: use a pointer so the field is omitted when not set.
		goType := jsonScalarType(protoTypeToGoType(field.Type))
		return "*" + goType
	}

	if field.IsEnum {
		// A name, or a number for a value with no name (tacplus#1295).
		if field.IsRepeated {
			return "[]json.RawMessage"
		}
		return "json.RawMessage"
	}

	if field.IsMessage {
		if field.IsRepeated {
			return "[]json.RawMessage"
		}
		if field.IsOptional {
			return "*json.RawMessage"
		}
		return "json.RawMessage"
	}

	goType := protoTypeToGoType(field.Type)
	if field.TypePackage != "" {
		goType = goImportAlias(field.TypePackage) + "." + goType
	}
	jsonType := jsonScalarType(goType)
	if field.IsRepeated {
		// Pointer elements, so a JSON null element is seen and fails (AP-21).
		return "[]*" + jsonType
	}
	if field.IsOptional && isScalarType(goType) {
		return "*" + jsonType
	}
	return jsonType
}

// jsonScalarType is the JSON helper struct's type for a scalar of goType: an
// integer or float in the helpers file's json<Type> (goJSONNumbers), which
// reads a JSON number or a string holding one, as proto3 JSON has it; bytes in
// jsonBytes (goJSONDecode), which reads every base64 spelling proto3 JSON
// does; any other scalar as it is.
func jsonScalarType(goType string) string {
	switch goType {
	case "int32", "int64", "uint32", "uint64", "float32", "float64":
		return "json" + strings.ToUpper(goType[:1]) + goType[1:]
	case "[]byte":
		return "jsonBytes"
	default:
		return goType
	}
}

// jsonScalarConv converts expr between goType and its JSON helper struct type,
// either way: a conversion where they differ, expr itself where they do not.
func jsonScalarConv(goType, to, expr string) string {
	if jsonScalarType(goType) == goType {
		return expr
	}
	return to + "(" + expr + ")"
}

// computeToJSONAssignment computes the Go code for a ToJSON field assignment.
func computeToJSONAssignment(msgName string, field model.Field, goFieldName string) string {
	if field.IsMap {
		if field.MapValueIsMessage {
			return computeMapMessageToJSONAssignment(field, goFieldName)
		}
		if field.MapValueIsEnum {
			return computeMapEnumToJSONAssignment(field, goFieldName)
		}
		goValueType := protoTypeToGoType(field.MapValueType)
		valueType := jsonScalarType(goValueType)
		return fmt.Sprintf(`%s: func() map[string]*%s {
if len(v.%s) == 0 { return nil }
result := make(map[string]*%s, len(v.%s))
for k, val := range v.%s {
val := %s
result[%s] = &val
}
return result
}(),`, goFieldName, valueType, goFieldName, valueType, goFieldName, goFieldName, jsonScalarConv(goValueType, valueType, "val"), mapKeyToStringExpr(field.MapKeyType, "k"))
	}
	if field.IsOneOf {
		return computeOneofToJSONAssignment(msgName, field, goFieldName)
	}
	if field.IsEnum {
		return computeEnumToJSONAssignment(field, goFieldName)
	}
	if field.IsMessage {
		return computeMessageToJSONAssignment(field, goFieldName)
	}
	goType := protoTypeToGoType(field.Type)
	jsonType := jsonScalarType(goType)
	if field.IsRepeated {
		return fmt.Sprintf(`%s: func() []*%s {
if len(v.%s) == 0 { return nil }
result := make([]*%s, len(v.%s))
for i := range v.%s {
result[i] = %s
}
return result
}(),`, goFieldName, jsonType, goFieldName, jsonType, goFieldName, goFieldName, jsonScalarConv(goType, "(*"+jsonType+")", "&v."+goFieldName+"[i]"))
	}
	// Scalar fields - direct copy
	if field.IsOptional {
		return fmt.Sprintf("%s: %s,", goFieldName, jsonScalarConv(goType, "(*"+jsonType+")", "v."+goFieldName))
	}
	return fmt.Sprintf("%s: %s,", goFieldName, jsonScalarConv(goType, jsonType, "v."+goFieldName))
}

func messageJSONMarshaler(pkg, typ string) string {
	if isWellKnownType(pkg) {
		return "protojson.Marshal"
	}
	if pkg != "" {
		return goImportAlias(pkg) + "." + typ + "ToJSON"
	}
	return typ + "ToJSON"
}

func computeMapMessageToJSONAssignment(field model.Field, goFieldName string) string {
	marshalFunc := messageJSONMarshaler(field.MapValueTypePackage, field.MapValueType)
	// JSON object keys are always strings. Convert non-string proto map keys.
	keyExpr := mapKeyToStringExpr(field.MapKeyType, "k")
	return fmt.Sprintf(`%s: func() map[string]json.RawMessage {
if len(v.%s) == 0 { return nil }
result := make(map[string]json.RawMessage, len(v.%s))
for k, item := range v.%s {
if item != nil {
if data, err := %s(item); err == nil {
result[%s] = data
}
}
}
return result
}(),`, goFieldName, goFieldName, goFieldName, goFieldName, marshalFunc, keyExpr)
}

// enumJSONFunc names the generated function for an enum type: its JSON value
// writer (suffix "JSONValue") or reader ("FromJSONValue").
func enumJSONFunc(pkg, typ, suffix string) string {
	if pkg != "" {
		return goImportAlias(pkg) + "." + typ + suffix
	}
	return typ + suffix
}

func computeMapEnumToJSONAssignment(field model.Field, goFieldName string) string {
	converterFunc := enumJSONFunc(field.MapValueTypePackage, field.MapValueType, "JSONValue")
	// JSON object keys are always strings. Convert non-string proto map keys.
	keyExpr := mapKeyToStringExpr(field.MapKeyType, "k")
	return fmt.Sprintf(`%s: func() map[string]json.RawMessage {
if len(v.%s) == 0 { return nil }
result := make(map[string]json.RawMessage, len(v.%s))
for k, val := range v.%s {
result[%s] = %s(val)
}
return result
}(),`, goFieldName, goFieldName, goFieldName, goFieldName, keyExpr, converterFunc)
}

func computeMapEnumFromJSONAssignment(field model.Field, goFieldName string) string {
	parserFunc := enumJSONFunc(field.MapValueTypePackage, field.MapValueType, "FromJSONValue")
	fullValueType := field.MapValueType
	if field.MapValueTypePackage != "" {
		fullValueType = goImportAlias(field.MapValueTypePackage) + "." + field.MapValueType
	}
	goKeyType := protoTypeToGoType(field.MapKeyType)
	// JSON object keys are always strings. Parse back to the proto map key type.
	keyConv := mapKeyFromStringBlock(field)
	return fmt.Sprintf(`// Parse enum map field: %s
if len(raw.%s) > 0 {
result.%s = make(map[%s]%s, len(raw.%s))
for k, v := range raw.%s {
%sparsed, err := %s(v)
if err != nil {
%s
}
result.%s[mapKey] = parsed
}
}`, goFieldName, goFieldName, goFieldName, goKeyType, fullValueType, goFieldName, goFieldName, keyConv, parserFunc, fromJSONFail(field, "err", "invalid value"), goFieldName)
}

// fromJSONFail is the generated statement that fails FromJSON on a value of
// field that cannot decode, where the value was once dropped (AP-21,
// tacplus#1295). The message names the field, not the value.
func fromJSONFail(field model.Field, errExpr, what string) string {
	return fmt.Sprintf("return nil, protoerrors.NewErrMissingInvalidData(%s, %q)", errExpr, field.Name+": "+what)
}

// jsonPresent is the generated condition that a singular field's raw JSON holds
// a value: a JSON null reads as the field left unset, as in Java and Rust, a
// google.protobuf.Value's included (pbjson cannot hold a present null).
func jsonPresent(rawExpr string) string {
	return fmt.Sprintf(`len(%s) > 0 && string(%s) != "null"`, rawExpr, rawExpr)
}

func computeOneofToJSONAssignment(msgName string, field model.Field, goFieldName string) string {
	if field.IsMessage {
		marshalFunc := messageJSONMarshaler(field.TypePackage, field.Type)
		return fmt.Sprintf(`%s: func() json.RawMessage {
if v.Get%s() == nil { return nil }
data, _ := %s(v.Get%s())
return data
}(),`, goFieldName, goFieldName, marshalFunc, goFieldName)
	}
	if field.IsEnum {
		converterFunc := enumJSONFunc(field.TypePackage, field.Type, "JSONValue")
		return fmt.Sprintf(`%s: func() json.RawMessage {
if v.Get%s() == 0 { return nil }
return %s(v.Get%s())
}(),`, goFieldName, goFieldName, converterFunc, goFieldName)
	}
	// Scalar oneof: written only when it is the member set, at its zero value
	// too, so it never displaces the member that is set.
	goType := protoTypeToGoType(field.Type)
	jsonType := jsonScalarType(goType)
	return fmt.Sprintf(`%s: func() *%s {
member, ok := v.%s.(*%s_%s)
if !ok { return nil }
val := %s
return &val
}(),`, goFieldName, jsonType, toGoFieldName(field.OneOfName), msgName, goFieldName, jsonScalarConv(goType, jsonType, "member."+goFieldName))
}

func computeEnumToJSONAssignment(field model.Field, goFieldName string) string {
	converterFunc := enumJSONFunc(field.TypePackage, field.Type, "JSONValue")

	if field.IsRepeated {
		return fmt.Sprintf(`%s: func() []json.RawMessage {
if len(v.%s) == 0 { return nil }
result := make([]json.RawMessage, len(v.%s))
for i, val := range v.%s {
result[i] = %s(val)
}
return result
}(),`, goFieldName, goFieldName, goFieldName, goFieldName, converterFunc)
	}
	if field.IsOptional {
		return fmt.Sprintf(`%s: func() json.RawMessage {
if v.%s == nil { return nil }
return %s(*v.%s)
}(),`, goFieldName, goFieldName, converterFunc, goFieldName)
	}
	return fmt.Sprintf(`%s: func() json.RawMessage {
if v.%s == 0 { return nil }
return %s(v.%s)
}(),`, goFieldName, goFieldName, converterFunc, goFieldName)
}

func computeMessageToJSONAssignment(field model.Field, goFieldName string) string {
	marshalFunc := messageJSONMarshaler(field.TypePackage, field.Type)
	if field.IsRepeated {
		return fmt.Sprintf(`%s: func() []json.RawMessage {
if len(v.%s) == 0 { return nil }
result := make([]json.RawMessage, 0, len(v.%s))
for _, item := range v.%s {
if item != nil {
if data, err := %s(item); err == nil {
result = append(result, data)
}
}
}
return result
}(),`, goFieldName, goFieldName, goFieldName, goFieldName, marshalFunc)
	}
	if field.IsOptional {
		return fmt.Sprintf(`%s: func() *json.RawMessage {
if v.%s == nil { return nil }
data, err := %s(v.%s)
if err != nil { return nil }
return &data
}(),`, goFieldName, goFieldName, marshalFunc, goFieldName)
	}
	return fmt.Sprintf(`%s: func() json.RawMessage {
if v.%s == nil { return nil }
data, _ := %s(v.%s)
return data
}(),`, goFieldName, goFieldName, marshalFunc, goFieldName)
}

// computeFromJSONAssignment computes the Go code for a FromJSON field assignment.
func computeFromJSONAssignment(msgName string, field model.Field, goFieldName string) string {
	if field.IsMap {
		if field.MapValueIsMessage {
			return computeMapMessageFromJSONAssignment(field, goFieldName)
		}
		if field.MapValueIsEnum {
			return computeMapEnumFromJSONAssignment(field, goFieldName)
		}
		keyType := protoTypeToGoType(field.MapKeyType)
		valueType := protoTypeToGoType(field.MapValueType)
		return fmt.Sprintf(`// Parse scalar map field: %s
if len(raw.%s) > 0 {
result.%s = make(map[%s]%s, len(raw.%s))
for k, val := range raw.%s {
if val == nil {
%s
}
%sresult.%s[mapKey] = %s
}
}`, goFieldName, goFieldName, goFieldName, keyType, valueType, goFieldName, goFieldName, fromJSONFail(field, "nil", "null element"), mapKeyFromStringBlock(field), goFieldName, jsonScalarConv(valueType, valueType, "*val"))
	}
	if field.IsOneOf {
		return computeOneofFromJSONAssignment(msgName, field, goFieldName)
	}
	if field.IsEnum {
		return computeEnumFromJSONAssignment(field, goFieldName)
	}
	if field.IsMessage {
		return computeMessageFromJSONAssignment(field, goFieldName)
	}
	if field.IsRepeated {
		goType := protoTypeToGoType(field.Type)
		return fmt.Sprintf(`// Parse repeated scalar field: %s
if len(raw.%s) > 0 {
result.%s = make([]%s, 0, len(raw.%s))
for _, val := range raw.%s {
if val == nil {
%s
}
result.%s = append(result.%s, %s)
}
}`, goFieldName, goFieldName, goFieldName, goType, goFieldName, goFieldName, fromJSONFail(field, "nil", "null element"), goFieldName, goFieldName, jsonScalarConv(goType, goType, "*val"))
	}
	// Non-message, non-enum field - direct assignment
	goType := protoTypeToGoType(field.Type)
	if field.IsOptional {
		return fmt.Sprintf("result.%s = %s", goFieldName, jsonScalarConv(goType, "(*"+goType+")", "raw."+goFieldName))
	}
	return fmt.Sprintf("result.%s = %s", goFieldName, jsonScalarConv(goType, goType, "raw."+goFieldName))
}

// computeStrictCheck renders the strict check of one message-typed field for
// CheckJSONStrict (tacplus#1275): a nested user message is checked with its own
// CheckJSONStrict, so an unknown key is refused at any depth, and a well-known
// type is decoded with jsonWellKnown, exactly as FromJSON decodes it. A JSON
// null is left to FromJSON's null rules, and so is everything else FromJSON
// refuses itself (AP-21, tacplus#1295): an enum value it does not read, a
// scalar of the wrong kind, a member past the first of a oneof. Every other
// field returns "".
func computeStrictCheck(field model.Field, goFieldName, jsonTag string) string {
	check := func(pkg, typ string, wellKnown bool, input string) string {
		if wellKnown {
			full := typ
			if pkg != "" {
				full = goImportAlias(pkg) + "." + typ
			}
			return fmt.Sprintf("jsonWellKnown(%s, &%s{})", input, full)
		}
		fn := typ + "CheckJSONStrict"
		if pkg != "" {
			fn = goImportAlias(pkg) + "." + fn
		}
		return fmt.Sprintf("%s(%s)", fn, input)
	}
	switch {
	case field.IsMap && field.MapValueIsMessage:
		return fmt.Sprintf(`for _, k := range slices.Sorted(maps.Keys(raw.%[1]s)) {
v := raw.%[1]s[k]
if %[4]s {
if err := %[2]s; err != nil {
return fmt.Errorf("%[3]s[%%s]: %%w", k, err)
}
}
}`, goFieldName, check(field.MapValueTypePackage, field.MapValueType, isWellKnownType(field.MapValueTypePackage), "v"), jsonTag, jsonPresent("v"))
	case field.IsMap || !field.IsMessage:
		return ""
	case field.IsRepeated:
		return fmt.Sprintf(`for i, item := range raw.%s {
if %s {
if err := %s; err != nil {
return fmt.Errorf("%s[%%d]: %%w", i, err)
}
}
}`, goFieldName, jsonPresent("item"), check(field.TypePackage, field.Type, isWellKnownType(field.TypePackage), "item"), jsonTag)
	case field.IsOptional && !field.IsOneOf:
		return fmt.Sprintf(`if raw.%s != nil && %s {
if err := %s; err != nil {
return fmt.Errorf("%s: %%w", err)
}
}`, goFieldName, jsonPresent("*raw."+goFieldName), check(field.TypePackage, field.Type, isWellKnownType(field.TypePackage), "*raw."+goFieldName), jsonTag)
	default:
		return fmt.Sprintf(`if %s {
if err := %s; err != nil {
return fmt.Errorf("%s: %%w", err)
}
}`, jsonPresent("raw."+goFieldName), check(field.TypePackage, field.Type, isWellKnownType(field.TypePackage), "raw."+goFieldName), jsonTag)
	}
}

// parseCollectionMessage emits the decode used for each repeated element or map value.
func parseCollectionMessage(pkg, fullType, input string) string {
	if isWellKnownType(pkg) {
		return fmt.Sprintf("parsed := &%s{}\ndecodeErr := jsonWellKnown(%s, parsed)", fullType, input)
	}
	return fmt.Sprintf("parsed, decodeErr := %sFromJSON(%s)", fullType, input)
}

func computeMapMessageFromJSONAssignment(field model.Field, goFieldName string) string {
	fullType := field.MapValueType
	if field.MapValueTypePackage != "" {
		fullType = goImportAlias(field.MapValueTypePackage) + "." + field.MapValueType
	}
	goKeyType := protoTypeToGoType(field.MapKeyType)
	// JSON object keys are always strings. Convert back to the proto map key type.
	keyConv := mapKeyFromStringBlock(field)
	return fmt.Sprintf(`// Parse map field: %s
if len(raw.%s) > 0 {
result.%s = make(map[%s]*%s, len(raw.%s))
for k, v := range raw.%s {
%s%s%s
if decodeErr != nil {
%s
}
result.%s[mapKey] = parsed
}
}`, goFieldName, goFieldName, goFieldName, goKeyType, fullType, goFieldName, goFieldName, keyConv, nullElementFail(field, field.MapValueTypePackage, "v"), parseCollectionMessage(field.MapValueTypePackage, fullType, "v"), fromJSONFail(field, "decodeErr", "invalid value"), goFieldName)
}

// nullElementFail is the generated check that fails FromJSON on a JSON null
// element or map value of a message type, which FromJSON would otherwise read as
// an empty message. A well-known type's null goes to protojson, as in Java.
func nullElementFail(field model.Field, pkg, input string) string {
	if isWellKnownType(pkg) {
		return ""
	}
	return fmt.Sprintf("if string(%s) == \"null\" {\n%s\n}\n", input, fromJSONFail(field, "nil", "null element"))
}

func computeOneofFromJSONAssignment(msgName string, field model.Field, goFieldName string) string {
	oneofGoFieldName := toGoFieldName(field.OneOfName)
	wrapperType := msgName + "_" + goFieldName
	present := jsonPresent("raw." + goFieldName)
	if field.IsMessage {
		isWellKnownType := field.TypePackage == "structpb" || field.TypePackage == "timestamppb" ||
			field.TypePackage == "durationpb" || field.TypePackage == "wrapperspb" ||
			field.TypePackage == "anypb" || field.TypePackage == "emptypb"

		if isWellKnownType {
			fullType := field.Type
			if field.TypePackage != "" {
				fullType = goImportAlias(field.TypePackage) + "." + field.Type
			}
			return fmt.Sprintf(`// Parse oneof well-known type: %s
if %s {
parsed := &%s{}
if err := jsonWellKnown(raw.%s, parsed); err != nil {
%s
}
result.%s = &%s{%s: parsed}
}`, goFieldName, jsonPresent("raw."+goFieldName), fullType, goFieldName, fromJSONFail(field, "err", "invalid value"), oneofGoFieldName, wrapperType, goFieldName)
		}

		unmarshalFunc := fmt.Sprintf("%sFromJSON", field.Type)
		if field.TypePackage != "" {
			unmarshalFunc = fmt.Sprintf("%s.%sFromJSON", goImportAlias(field.TypePackage), field.Type)
		}
		return fmt.Sprintf(`// Parse oneof field: %s
if %s {
parsed, err := %s(raw.%s)
if err != nil {
%s
}
result.%s = &%s{%s: parsed}
}`, goFieldName, present, unmarshalFunc, goFieldName, fromJSONFail(field, "err", "invalid value"), oneofGoFieldName, wrapperType, goFieldName)
	}
	if field.IsEnum {
		parserFunc := enumJSONFunc(field.TypePackage, field.Type, "FromJSONValue")
		return fmt.Sprintf(`// Parse oneof enum field: %s
if %s {
parsed, err := %s(raw.%s)
if err != nil {
%s
}
result.%s = &%s{%s: parsed}
}`, goFieldName, present, parserFunc, goFieldName, fromJSONFail(field, "err", "invalid value"), oneofGoFieldName, wrapperType, goFieldName)
	}
	// Scalar oneof
	goType := protoTypeToGoType(field.Type)
	return fmt.Sprintf(`// Parse oneof scalar field: %s
if raw.%s != nil {
result.%s = &%s{%s: %s}
}`, goFieldName, goFieldName, oneofGoFieldName, wrapperType, goFieldName, jsonScalarConv(goType, goType, "*raw."+goFieldName))
}

func computeEnumFromJSONAssignment(field model.Field, goFieldName string) string {
	parserFunc := enumJSONFunc(field.TypePackage, field.Type, "FromJSONValue")

	fullType := field.Type
	if field.TypePackage != "" {
		fullType = goImportAlias(field.TypePackage) + "." + field.Type
	}

	if field.IsRepeated {
		return fmt.Sprintf(`// Parse repeated enum field: %s
if len(raw.%s) > 0 {
result.%s = make([]%s, 0, len(raw.%s))
for _, val := range raw.%s {
parsed, err := %s(val)
if err != nil {
%s
}
result.%s = append(result.%s, parsed)
}
}`, goFieldName, goFieldName, goFieldName, fullType, goFieldName, goFieldName, parserFunc, fromJSONFail(field, "err", "invalid element"), goFieldName, goFieldName)
	}

	assignOp := fmt.Sprintf("result.%s = parsed", goFieldName)
	if field.IsOptional {
		assignOp = fmt.Sprintf("result.%s = &parsed", goFieldName)
	}

	return fmt.Sprintf(`// Parse enum field: %s
if %s {
parsed, err := %s(raw.%s)
if err != nil {
%s
}
%s
}`, goFieldName, jsonPresent("raw."+goFieldName), parserFunc, goFieldName, fromJSONFail(field, "err", "invalid value"), assignOp)
}

func computeMessageFromJSONAssignment(field model.Field, goFieldName string) string {
	fullType := field.Type
	if field.TypePackage != "" {
		fullType = goImportAlias(field.TypePackage) + "." + field.Type
	}
	if field.IsRepeated {
		return fmt.Sprintf(`// Parse repeated message field: %s
if len(raw.%s) > 0 {
result.%s = make([]*%s, 0, len(raw.%s))
for _, itemJSON := range raw.%s {
%s%s
if decodeErr != nil {
%s
}
result.%s = append(result.%s, parsed)
}
}`, goFieldName, goFieldName, goFieldName, fullType, goFieldName, goFieldName, nullElementFail(field, field.TypePackage, "itemJSON"), parseCollectionMessage(field.TypePackage, fullType, "itemJSON"), fromJSONFail(field, "decodeErr", "invalid element"), goFieldName, goFieldName)
	}

	if isWellKnownType(field.TypePackage) {
		if field.IsOptional {
			return fmt.Sprintf(`// Parse optional well-known type: %s
if raw.%s != nil && %s {
result.%s = &%s{}
if err := jsonWellKnown(*raw.%s, result.%s); err != nil {
%s
}
}`, goFieldName, goFieldName, jsonPresent("*raw."+goFieldName), goFieldName, fullType, goFieldName, goFieldName, fromJSONFail(field, "err", "invalid value"))
		}
		return fmt.Sprintf(`// Parse well-known type: %s
if %s {
result.%s = &%s{}
if err := jsonWellKnown(raw.%s, result.%s); err != nil {
%s
}
}`, goFieldName, jsonPresent("raw."+goFieldName), goFieldName, fullType, goFieldName, goFieldName, fromJSONFail(field, "err", "invalid value"))
	}

	fromJSONFunc := fullType + "FromJSON"
	if field.IsOptional {
		return fmt.Sprintf(`// Parse optional message field: %s
if raw.%s != nil && %s {
parsed, err := %s(*raw.%s)
if err != nil {
%s
}
result.%s = parsed
}`, goFieldName, goFieldName, jsonPresent("*raw."+goFieldName), fromJSONFunc, goFieldName, fromJSONFail(field, "err", "invalid value"), goFieldName)
	}
	return fmt.Sprintf(`// Parse message field: %s
if %s {
parsed, err := %s(raw.%s)
if err != nil {
%s
}
result.%s = parsed
}`, goFieldName, jsonPresent("raw."+goFieldName), fromJSONFunc, goFieldName, fromJSONFail(field, "err", "invalid value"), goFieldName)
}

// protoTypeToGoType converts proto types to Go types
func protoTypeToGoType(protoType string) string {
	switch protoType {
	case "string":
		return "string"
	case "int32", "sint32", "sfixed32":
		return "int32"
	case "int64", "sint64", "sfixed64":
		return "int64"
	case "uint32", "fixed32":
		return "uint32"
	case "uint64", "fixed64":
		return "uint64"
	case "float":
		return "float32"
	case "double":
		return "float64"
	case "bool":
		return "bool"
	case "bytes":
		return "[]byte"
	default:
		return protoType
	}
}

// mapKeyToStringExpr returns a Go expression that converts a map key variable
// to a string. JSON object keys are always strings, so non-string proto map
// key types need conversion when serializing to JSON.
func mapKeyToStringExpr(protoKeyType, varName string) string {
	switch protoKeyType {
	case "string":
		return varName
	case "int32", "sint32", "sfixed32":
		return fmt.Sprintf("strconv.FormatInt(int64(%s), 10)", varName)
	case "int64", "sint64", "sfixed64":
		return fmt.Sprintf("strconv.FormatInt(%s, 10)", varName)
	case "uint32", "fixed32":
		return fmt.Sprintf("strconv.FormatUint(uint64(%s), 10)", varName)
	case "uint64", "fixed64":
		return fmt.Sprintf("strconv.FormatUint(%s, 10)", varName)
	case "bool":
		return fmt.Sprintf("strconv.FormatBool(%s)", varName)
	default:
		return fmt.Sprintf("fmt.Sprint(%s)", varName)
	}
}

// mapKeyFromStringBlock returns Go code that parses a string key back to the
// proto map key type. For string keys this is a simple assignment; for numeric
// and bool keys it emits a parse that fails FromJSON on a key that does not
// parse (AP-21, tacplus#1295), an integer key not in JSON's number grammar
// (jsonIntegerKey) included. The parsed result is always in "mapKey".
func mapKeyFromStringBlock(field model.Field) string {
	fail := fromJSONFail(field, "err", "invalid map key")
	grammar := "if !jsonIntegerKey(k) {\n" + fromJSONFail(field, "nil", "invalid map key") + "\n}\n"
	switch field.MapKeyType {
	case "string":
		return "mapKey := k\n"
	case "int32", "sint32", "sfixed32":
		return grammar + `mapKeyI64, err := strconv.ParseInt(k, 10, 32)
if err != nil {
` + fail + `
}
mapKey := int32(mapKeyI64)
`
	case "int64", "sint64", "sfixed64":
		return grammar + `mapKey, err := strconv.ParseInt(k, 10, 64)
if err != nil {
` + fail + `
}
`
	case "uint32", "fixed32":
		return grammar + `mapKeyU64, err := strconv.ParseUint(k, 10, 32)
if err != nil {
` + fail + `
}
mapKey := uint32(mapKeyU64)
`
	case "uint64", "fixed64":
		return grammar + `mapKey, err := strconv.ParseUint(k, 10, 64)
if err != nil {
` + fail + `
}
`
	case "bool":
		// Only true and false, as in Java and Rust: strconv.ParseBool also
		// reads 1, t and TRUE.
		return `var mapKey bool
switch k {
case "true":
mapKey = true
case "false":
default:
` + fromJSONFail(field, "nil", "invalid map key") + `
}
`
	default:
		return "mapKey := k\n"
	}
}

// isScalarType returns true if the type is a scalar type that needs pointer handling
func isScalarType(goType string) bool {
	switch goType {
	case "string", "int32", "int64", "uint32", "uint64", "float32", "float64", "bool", "[]byte":
		return true
	default:
		return false
	}
}
