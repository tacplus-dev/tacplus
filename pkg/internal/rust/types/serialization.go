// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/model"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/strutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/tmplutil"
	"github.com/tacplus-dev/tacplus/templates"
)

// rustEnumFieldInfo describes an enum field for serialization normalization.
type rustEnumFieldInfo struct {
	FieldName    string // proto/json field name (e.g., "token_purpose")
	CamelName    string // the key pbjson writes: lowerCamelCase (e.g., "tokenPurpose"), or the (spec.json_key)
	EnumTypeName string // Rust enum type, possibly with crate path (e.g., "Level" or "crate::sys::logger::logger::Level")
	IsRepeated   bool
	IsMap        bool // a map whose values are this enum
}

// rustMessageFieldInfo describes a sub-message field that needs recursive enum normalization.
type rustMessageFieldInfo struct {
	FieldName   string // proto/json field name (e.g., "logger")
	CamelName   string // the key pbjson writes: lowerCamelCase (e.g., "logger"), or the (spec.json_key)
	NormalizeFn string // e.g., "normalize_logger_config_enums"
	StringifyFn string // e.g., "stringify_logger_config_enums"
	IsRepeated  bool
	IsMap       bool   // a map whose values are this message
	CratePath   string // fully qualified crate path for cross-package (e.g., "crate::sys::logger::logger"), empty for same-package
}

// rustNullField is a field whose JSON null the normalizer removes, so it reads
// as unset.
type rustNullField struct {
	FieldName string // proto/json field name
	CamelName string // the key pbjson writes (rustJsonKey)
}

// rustJsonAlias is one (spec.json_aliases) key, read as the field's own key.
type rustJsonAlias struct {
	Alias     string
	Canonical string   // the field's json_key, or its proto name (pbjson reads both)
	Keys      []string // the field's own keys (rustFieldKeys)
}

// rustCheckField is a field check_<msg>_json checks before pbjson reads it: a
// number scalar (Value), singular, repeated or a map value, and an integer map
// key (IntKey).
type rustCheckField struct {
	Field  string   // proto name, for the error
	Keys   []string // the keys pbjson reads it under (rustFieldKeys)
	Shape  string   // "single", "list" or "map"
	Value  string   // the value's JsonNumber kind, or "" when it is not a number
	IntKey bool     // a map whose keys are integers
}

// rustCheckMessage is a message field whose own check_<msg>_json is called.
type rustCheckMessage struct {
	Keys      []string
	Shape     string
	CheckFn   string // e.g. "check_decode_tag_json"
	CratePath string // as rustMessageFieldInfo's
}

// rustTextField is a field whose JSON strings the normalizer rewrites before
// pbjson reads them, singular, repeated or a map value:
//   - a number wrapper (google.protobuf.Int64Value, FloatValue and the like),
//     which prost holds as a bare number that pbjson reads from a JSON number
//     only: a string holding one in JSON's grammar is read as the number, as
//     proto3 JSON writes an Int64Value and Go and Java read it. A FloatValue's
//     string is parsed as a float32 and widened exactly, so it rounds once.
//   - bytes, whose base64 may set the unused low bits of its last character,
//     which protojson and Java's decoder ignore and pbjson's base64 engine
//     refuses: they are cleared. (Not a BytesValue: prost holds one as a
//     Vec<u8>, which serde reads as a JSON array of numbers.)
type rustTextField struct {
	Keys  []string
	Shape string // "single", "list" or "map"
	Kind  string // the JsonText variant: I32, I64, U32, U64, F32, F64 or Base64
}

// rustWrapperKinds maps each number wrapper to the JsonNumber kind its value
// is checked as and the JsonText kind its string is read as.
var rustWrapperKinds = map[string][2]string{
	"Int32Value":  {"JsonNumber::Int", "I32"},
	"Int64Value":  {"JsonNumber::Int", "I64"},
	"UInt32Value": {"JsonNumber::Int", "U32"},
	"UInt64Value": {"JsonNumber::Int", "U64"},
	"FloatValue":  {"JsonNumber::Float32", "F32"},
	"DoubleValue": {"JsonNumber::Float64", "F64"},
}

// rustFieldKeys is the keys pbjson reads a field under: its json_name
// (rustJsonKey) and its proto name.
func rustFieldKeys(field model.Field) []string {
	if key := rustJsonKey(field); key != field.Name {
		return []string{key, field.Name}
	}
	return []string{field.Name}
}

// rustJsonNumberKind is the JsonNumber kind check_<msg>_json holds a scalar of
// protoType to, or "" for a scalar that is not a number.
func rustJsonNumberKind(protoType string) string {
	switch protoType {
	case "int32", "int64", "uint32", "uint64", "sint32", "sint64", "fixed32", "fixed64", "sfixed32", "sfixed64":
		return "JsonNumber::Int"
	case "float":
		return "JsonNumber::Float32"
	case "double":
		return "JsonNumber::Float64"
	}
	return ""
}

// rustChecks lists what check_<msg>_json checks in msg (AP-21, tacplus#1295):
// its number scalars and integer map keys, which pbjson reads with str::parse
// (a leading + or zeros, -0, "inf", ".5", a float out of range as an
// infinity), and its message fields that have a check of their own; and the
// fields whose strings the normalizer rewrites (rustTextField).
func rustChecks(msg model.Message, protoByPkg map[string]model.ProtoFile, currentPkg string) ([]rustCheckField, []rustCheckMessage, []rustTextField) {
	var fields []rustCheckField
	var messages []rustCheckMessage
	var texts []rustTextField
	for _, field := range msg.Fields {
		keys := rustFieldKeys(field)
		shape := "single"
		if field.IsMap {
			shape = "map"
		} else if field.IsRepeated {
			shape = "list"
		}
		// The value's type: a map's value type, else the field's.
		vtyp, vpkg, vmsg, venum := field.Type, field.TypePackage, field.IsMessage && !field.IsMap, field.IsEnum
		if field.IsMap {
			vtyp, vpkg, vmsg, venum = field.MapValueType, field.MapValueTypePackage, field.MapValueIsMessage, field.MapValueIsEnum
		}
		value := ""
		if !vmsg && !venum {
			value = rustJsonNumberKind(vtyp)
		}
		if w, ok := rustWrapperKinds[vtyp]; ok && vmsg && vpkg == "wrapperspb" {
			value = w[0]
			texts = append(texts, rustTextField{Keys: keys, Shape: shape, Kind: w[1]})
		}
		if !vmsg && !venum && vtyp == "bytes" {
			texts = append(texts, rustTextField{Keys: keys, Shape: shape, Kind: "Base64"})
		}
		intKey := field.IsMap && rustJsonNumberKind(field.MapKeyType) == "JsonNumber::Int"
		if intKey || value != "" {
			fields = append(fields, rustCheckField{Field: field.Name, Keys: keys, Shape: shape, Value: value, IntKey: intKey})
		}
		typ, typPkg, isMessage := field.Type, field.TypePackage, field.IsMessage && !field.IsMap
		if field.IsMap {
			typ, typPkg, isMessage = field.MapValueType, field.MapValueTypePackage, field.MapValueIsMessage
		}
		if !isMessage {
			continue
		}
		pkg := typPkg
		if pkg == "" {
			pkg = currentPkg
		}
		pf, ok := protoByPkg[pkg]
		sub := findMessage(pkg, typ, protoByPkg)
		if !ok || sub == nil || !rustHelpersGenerated(pf) {
			continue
		}
		cratePath := ""
		if typPkg != "" {
			cratePath = fmt.Sprintf("crate::%s::%s", strings.ReplaceAll(filepath.Dir(pf.RelPath), "/", "::"), typPkg)
		}
		messages = append(messages, rustCheckMessage{Keys: keys, Shape: shape, CheckFn: "check_" + strutil.ToSnakeCase(toProstTypeName(sub.Name)) + "_json", CratePath: cratePath})
	}
	return fields, messages, texts
}

// rustSerializationData holds pre-computed data for the serialization template.
type rustSerializationData struct {
	TypeName           string
	SnakeName          string
	NeedsNormalization bool // true if there are enum, alias, null-read or message fields needing normalization, or fields check_<msg>_json checks
	EnumFields         []rustEnumFieldInfo
	MessageFields      []rustMessageFieldInfo
	// NullFields read a JSON null as unset (rustNullFields).
	NullFields []rustNullField
	// Aliases are renamed to their field's key before deserialization, as Go's
	// FromJSON does (an alias never overrides the canonical key).
	Aliases []rustJsonAlias
	// CheckFields and CheckMessages are what check_<msg>_json checks, and
	// TextFields the fields whose strings the normalizer rewrites (rustChecks).
	CheckFields   []rustCheckField
	CheckMessages []rustCheckMessage
	TextFields    []rustTextField
	// Spellings are the keys of each field read under more than one, and of
	// each oneof's members, for the strict decode to refuse more than one of
	// them, present even as null (tacplus#1275).
	Spellings []rustJsonSpelling
}

// rustJsonSpelling is a set of keys the strict decode refuses more than one
// of, as a Rust array literal, and the refusal's words.
type rustJsonSpelling struct {
	What string
	Keys string
}

// rustJsonSpellings lists msg's fields read under more than one key (their
// pbjson key, their proto name, then their json_aliases), then each oneof with
// its members' keys. The normalizer removes a JSON null field and renames an
// alias, so it would keep one of two keys, or of two members, and drop the
// other; pbjson would never see both. The strict decode refuses that before
// either runs, as Go and Java do.
func rustJsonSpellings(msg model.Message) []rustJsonSpelling {
	var out []rustJsonSpelling
	add := func(what string, keys []string) {
		quoted := make([]string, len(keys))
		for i, k := range keys {
			quoted[i] = strconv.Quote(k)
		}
		out = append(out, rustJsonSpelling{What: what, Keys: "[" + strings.Join(quoted, ", ") + "]"})
	}
	var oneofs []string
	oneofKeys := map[string][]string{}
	for _, field := range msg.Fields {
		keys := rustFieldKeys(field)
		for _, k := range field.JsonAliases {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		if len(keys) > 1 {
			add(fmt.Sprintf("duplicate field %q", field.Name), keys)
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
			add(fmt.Sprintf("more than one member of oneof %q", name), oneofKeys[name])
		}
	}
	return out
}

// rustJsonKey is the key pbjson writes a field under: its (spec.json_key),
// which injectJsonNameForJsonKey made its json_name, or lowerCamelCase.
func rustJsonKey(field model.Field) string {
	if field.JsonKey != "" {
		return field.JsonKey
	}
	return strutil.ToLowerCamelCase(field.Name)
}

// rustNullFields lists msg's fields whose JSON null reads as unset, as proto3
// JSON has it and Go's and Java's FromJSON read it: pbjson refuses a null for a
// scalar, repeated or map field (tacplus#1295). Not a singular
// google.protobuf.Value, which pbjson reads as unset itself (its Option cannot
// hold a present null), as Go and Java now read it.
func rustNullFields(msg model.Message) []rustNullField {
	var fields []rustNullField
	for _, field := range msg.Fields {
		if field.TypePackage == "structpb" && field.Type == "Value" && !field.IsRepeated && !field.IsMap {
			continue
		}
		fields = append(fields, rustNullField{FieldName: field.Name, CamelName: rustJsonKey(field)})
	}
	return fields
}

// rustJsonAliases lists msg's (spec.json_aliases) keys with the key each is
// read as.
func rustJsonAliases(msg model.Message) []rustJsonAlias {
	var aliases []rustJsonAlias
	for _, field := range msg.Fields {
		canonical := field.Name
		if field.JsonKey != "" {
			canonical = field.JsonKey
		}
		for _, alias := range field.JsonAliases {
			aliases = append(aliases, rustJsonAlias{Alias: alias, Canonical: canonical, Keys: rustFieldKeys(field)})
		}
	}
	return aliases
}

// writeSerialization writes serialization functions to the shared builder.
// allProtos is the full set of parsed proto files, needed to resolve cross-package
// message fields when determining if they contain enum fields.
func writeSerialization(b *strings.Builder, pf model.ProtoFile, allProtos []model.ProtoFile) {
	if len(pf.Messages) == 0 {
		return
	}

	// Build a lookup of package -> proto file for cross-package resolution
	protoByPkg := make(map[string]model.ProtoFile)
	for _, p := range allProtos {
		protoByPkg[p.Package] = p
	}

	b.WriteString("// ---- Serialization ----\n\n")

	// Shared utility: normalize YAML floats that represent whole numbers to integers.
	// Go's yaml.v3 serializes int64 values through map[string]any as float64,
	// producing scientific notation (e.g., 1.773884836e+09). Rust's serde cannot
	// deserialize these floats into i64 fields. This function recursively walks
	// the JSON Value tree and converts whole-number floats to i64.
	b.WriteString(`/// Recursively converts JSON float values that represent whole numbers to integers.
/// This handles Go's yaml.v3 serializing int64 as float64 scientific notation.
fn normalize_yaml_numbers(v: &mut serde_json::Value) {
    match v {
        serde_json::Value::Number(n) => {
            if let Some(f) = n.as_f64() {
                if f.fract() == 0.0 && f >= (i64::MIN as f64) && f <= (i64::MAX as f64) {
                    *v = serde_json::Value::Number(serde_json::Number::from(f as i64));
                }
            }
        }
        serde_json::Value::Object(map) => {
            for val in map.values_mut() {
                normalize_yaml_numbers(val);
            }
        }
        serde_json::Value::Array(arr) => {
            for item in arr.iter_mut() {
                normalize_yaml_numbers(item);
            }
        }
        _ => {}
    }
}

/// The number kinds check_*_json holds a JSON scalar to.
#[derive(Clone, Copy)]
#[allow(dead_code)]
enum JsonNumber {
    Int,
    Float32,
    Float64,
}

/// Reports whether s is an integer in JSON's number grammar: ASCII digits, no
/// sign but a leading minus, no leading zero, not -0. pbjson's str::parse also
/// reads a leading + and zeros (AP-21, tacplus#1295).
#[allow(dead_code)]
fn json_int_text(s: &str) -> bool {
    let digits = s.strip_prefix('-').unwrap_or(s);
    !digits.is_empty()
        && digits.bytes().all(|b| b.is_ascii_digit())
        && (!digits.starts_with('0') || digits.len() == s.len() && digits.len() == 1)
}

/// Reports whether s is a number in JSON's number grammar. str::parse also
/// reads a leading +, ".5", "5.", "inf" and "nan" in any case.
#[allow(dead_code)]
fn json_float_text(s: &str) -> bool {
    let b = s.as_bytes();
    let digits = |mut i: usize| {
        let start = i;
        while i < b.len() && b[i].is_ascii_digit() {
            i += 1;
        }
        (i, i - start)
    };
    let mut i = usize::from(b.first() == Some(&b'-'));
    let (end, n) = digits(i);
    if n == 0 || n > 1 && b[i] == b'0' {
        return false;
    }
    i = end;
    if b.get(i) == Some(&b'.') {
        let (end, n) = digits(i + 1);
        if n == 0 {
            return false;
        }
        i = end;
    }
    if matches!(b.get(i), Some(b'e' | b'E')) {
        i += 1;
        if matches!(b.get(i), Some(b'+' | b'-')) {
            i += 1;
        }
        let (end, n) = digits(i);
        if n == 0 {
            return false;
        }
        i = end;
    }
    i == b.len()
}

/// Checks a number scalar's JSON value as Go and Java read it: a string holds
/// an integer, or for a float a number or NaN, Infinity or -Infinity, in JSON's
/// grammar; a float is in its type's range, where pbjson reads an infinity.
/// Anything else is left to pbjson.
#[allow(dead_code)]
fn json_check_number(v: &serde_json::Value, kind: JsonNumber, field: &str) -> Result<(), String> {
    let ok = match (v, kind) {
        (serde_json::Value::String(s), JsonNumber::Int) => json_int_text(s),
        (serde_json::Value::String(s), _) if s == "NaN" || s == "Infinity" || s == "-Infinity" => true,
        (serde_json::Value::String(s), JsonNumber::Float32) => json_float_text(s) && s.parse::<f32>().is_ok_and(f32::is_finite),
        (serde_json::Value::String(s), JsonNumber::Float64) => json_float_text(s) && s.parse::<f64>().is_ok_and(f64::is_finite),
        (serde_json::Value::Number(n), JsonNumber::Float32) => n.as_f64().is_none_or(|f| (f as f32).is_finite()),
        _ => true,
    };
    if ok {
        Ok(())
    } else {
        Err(format!("{field}: not a number in range"))
    }
}

/// The strings the normalizer rewrites before pbjson reads them (json_text_read).
#[derive(Clone, Copy)]
#[allow(dead_code)]
enum JsonText {
    I32,
    I64,
    U32,
    U64,
    F32,
    F64,
    Base64,
}

/// Rewrites the JSON string v as pbjson can read it, as Go and Java read it
/// (AP-21, tacplus#1295); anything else is left for check_*_json and pbjson.
/// A number wrapper's string in JSON's grammar becomes the number: pbjson
/// reads a wrapper from a JSON number only. A FloatValue's is parsed as a
/// float32 and widened exactly, so it rounds once, as Go and Java round it.
/// NaN and the infinities stay strings, which pbjson refuses for a wrapper:
/// serde_json's numbers cannot hold them. Go and Java read them (a documented
/// deviation, docs/USER.md).
/// Base64's unused low bits in its last character are cleared: protojson
/// and Java's decoder ignore them, and pbjson's base64 engine refuses them.
#[allow(dead_code)]
fn json_text_read(v: &mut serde_json::Value, kind: JsonText) {
    let Some(s) = v.as_str() else {
        return;
    };
    let int = |s: &str| json_int_text(s).then_some(());
    let read = match kind {
        JsonText::I32 => int(s).and_then(|()| s.parse::<i32>().ok()).map(serde_json::Value::from),
        JsonText::I64 => int(s).and_then(|()| s.parse::<i64>().ok()).map(serde_json::Value::from),
        JsonText::U32 => int(s).and_then(|()| s.parse::<u32>().ok()).map(serde_json::Value::from),
        JsonText::U64 => int(s).and_then(|()| s.parse::<u64>().ok()).map(serde_json::Value::from),
        JsonText::F32 => json_float_text(s)
            .then(|| s.parse::<f32>().ok().filter(|f| f.is_finite()))
            .flatten()
            .and_then(|f| serde_json::Number::from_f64(f64::from(f)))
            .map(serde_json::Value::Number),
        JsonText::F64 => json_float_text(s)
            .then(|| s.parse::<f64>().ok().filter(|f| f.is_finite()))
            .flatten()
            .and_then(serde_json::Number::from_f64)
            .map(serde_json::Value::Number),
        JsonText::Base64 => json_base64_canonical(s).map(serde_json::Value::String),
    };
    if let Some(read) = read {
        *v = read;
    }
}

/// Returns base64 text s with the unused low bits of its last character
/// cleared, or None when they are clear or s is not base64 that has them (a
/// length of 2 or 3 past a multiple of 4, its padding aside). The cleared
/// character is the same in the standard and URL-safe alphabets.
#[allow(dead_code)]
fn json_base64_canonical(s: &str) -> ::std::option::Option<String> {
    const STANDARD: &[u8] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let data = s.trim_end_matches('=');
    let unused = match data.len() % 4 {
        2 => 4,
        3 => 2,
        _ => return None,
    };
    let last = *data.as_bytes().last()?;
    let index = match last {
        b'-' => 62,
        b'_' => 63,
        _ => STANDARD.iter().position(|&c| c == last)?,
    };
    let cleared = STANDARD[index & !((1 << unused) - 1)];
    if cleared == last {
        return None;
    }
    let mut out = s.to_string();
    out.replace_range(data.len() - 1..data.len(), std::str::from_utf8(&[cleared]).ok()?);
    Some(out)
}

/// Fails on a JSON document with a duplicate key in any of its objects, or
/// nested more than 100 arrays and objects deep, as Go and Java do: serde_json's
/// Value keeps the last duplicate, and nests up to 128 deep (AP-21, tacplus#1295).
#[allow(dead_code)]
fn json_duplicate_key_check(data: &[u8]) -> Result<(), String> {
    use serde::de::DeserializeSeed;
    // The depth of the value being read: the document's is 0.
    struct Check(usize);
    impl<'de> serde::de::DeserializeSeed<'de> for Check {
        type Value = ();
        fn deserialize<D: serde::Deserializer<'de>>(self, d: D) -> Result<(), D::Error> {
            d.deserialize_any(self)
        }
    }
    impl Check {
        // The depth of an array's or object's values.
        fn inner<E: serde::de::Error>(&self) -> Result<usize, E> {
            if self.0 == 100 {
                return Err(E::custom("JSON nested more than 100 levels"));
            }
            Ok(self.0 + 1)
        }
    }
    impl<'de> serde::de::Visitor<'de> for Check {
        type Value = ();
        fn expecting(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
            f.write_str("a JSON value")
        }
        fn visit_bool<E>(self, _: bool) -> Result<(), E> {
            Ok(())
        }
        fn visit_i64<E>(self, _: i64) -> Result<(), E> {
            Ok(())
        }
        fn visit_u64<E>(self, _: u64) -> Result<(), E> {
            Ok(())
        }
        fn visit_f64<E>(self, _: f64) -> Result<(), E> {
            Ok(())
        }
        fn visit_str<E>(self, _: &str) -> Result<(), E> {
            Ok(())
        }
        fn visit_unit<E>(self) -> Result<(), E> {
            Ok(())
        }
        fn visit_seq<A: serde::de::SeqAccess<'de>>(self, mut seq: A) -> Result<(), A::Error> {
            let depth = self.inner()?;
            while seq.next_element_seed(Check(depth))?.is_some() {}
            Ok(())
        }
        fn visit_map<A: serde::de::MapAccess<'de>>(self, mut map: A) -> Result<(), A::Error> {
            let depth = self.inner()?;
            let mut keys = std::collections::HashSet::new();
            while let Some(key) = map.next_key::<String>()? {
                if !keys.insert(key.clone()) {
                    return Err(serde::de::Error::custom(format!("duplicate key {key:?}")));
                }
                map.next_value_seed(Check(depth))?;
            }
            Ok(())
        }
    }
    let mut de = serde_json::Deserializer::from_slice(data);
    Check(0)
        .deserialize(&mut de)
        .and_then(|()| de.end())
        .map_err(|e| format!("Failed to parse JSON: {}", e))
}

/// YAML is read as YAML 1.2 Core: only true and false are booleans, and a plain
/// number with leading zeros or underscores stays a string (as serde_yaml read it).
fn yaml_read_options() -> serde_saphyr::Options {
    serde_saphyr::options! {
        strict_booleans: true,
        leading_zero_numbers_as_strings: true,
        underscored_numbers_as_strings: true,
    }
}
`)

	// Generate serialization functions for each message
	needs := map[string]bool{}
	for _, msg := range pf.Messages {
		if err := generateMessageSerialization(b, msg, pf, protoByPkg, needs); err != nil {
			fmt.Fprintf(b, "// ERROR generating serialization for %s: %s\n", msg.Name, err)
		}
	}
}

// collectEnumInfo walks a message's fields to find enum and message fields
// that need normalization. A message field needs it when its type reaches an
// enum or (spec.json_aliases) field at any depth (needsNormalization): every
// such field gets its call, whatever its siblings reach (tacplus#1059), and a
// field of the message's own type calls the message's own normalizer.
// needs memoizes needsNormalization by "pkg.Type".
func collectEnumInfo(msg model.Message, currentPkg string, protoByPkg map[string]model.ProtoFile, needs map[string]bool) ([]rustEnumFieldInfo, []rustMessageFieldInfo) {
	var enumFields []rustEnumFieldInfo
	var messageFields []rustMessageFieldInfo

	for _, field := range msg.Fields {
		// A map's values are normalized as a repeated field's elements are, so
		// a name Go or Java wrote in a map value reads too (tacplus#1295).
		typ, typPkg, isEnum, isMessage := field.Type, field.TypePackage, field.IsEnum, field.IsMessage && !field.IsMap
		if field.IsMap {
			typ, typPkg, isEnum, isMessage = field.MapValueType, field.MapValueTypePackage, field.MapValueIsEnum, field.MapValueIsMessage
		}
		if isEnum {
			// Skip enums from the spec package — spec helpers are not generated
			// (spec has a module conflict) and spec enums don't appear in config files
			enumPkg := typPkg
			if enumPkg == "" {
				enumPkg = currentPkg
			}
			if enumPkg == "spec" {
				continue
			}

			enumTypeName := toProstEnumName(typ)
			// Qualify cross-package enum types with crate path
			if typPkg != "" {
				pf, ok := protoByPkg[typPkg]
				if ok {
					parentDir := filepath.Dir(pf.RelPath)
					enumTypeName = fmt.Sprintf("%s::%s::%s",
						"crate", strings.ReplaceAll(parentDir, "/", "::"),
						typPkg+"::"+enumTypeName)
				}
			}
			camelName := rustJsonKey(field)
			enumFields = append(enumFields, rustEnumFieldInfo{
				FieldName:    field.Name,
				CamelName:    camelName,
				EnumTypeName: enumTypeName,
				IsRepeated:   field.IsRepeated && !field.IsMap,
				IsMap:        field.IsMap,
			})
		} else if isMessage {
			pkg := typPkg
			if pkg == "" {
				pkg = currentPkg
			}
			subMsg := findMessage(pkg, typ, protoByPkg)
			if subMsg != nil && needsNormalization(pkg, typ, protoByPkg, needs) {
				subTypeName := toProstTypeName(subMsg.Name)
				subSnake := strutil.ToSnakeCase(subTypeName)

				// Determine crate path for cross-package sub-messages
				cratePath := ""
				if typPkg != "" {
					pf, ok := protoByPkg[typPkg]
					if ok {
						parentDir := filepath.Dir(pf.RelPath)
						cratePath = fmt.Sprintf("crate::%s::%s", strings.ReplaceAll(parentDir, "/", "::"), typPkg)
					}
				}

				camelName := rustJsonKey(field)
				messageFields = append(messageFields, rustMessageFieldInfo{
					FieldName:   field.Name,
					CamelName:   camelName,
					NormalizeFn: "normalize_" + subSnake + "_enums",
					StringifyFn: "stringify_" + subSnake + "_enums",
					IsRepeated:  field.IsRepeated && !field.IsMap,
					IsMap:       field.IsMap,
					CratePath:   cratePath,
				})
			}
		}
	}

	return enumFields, messageFields
}

// needsNormalization reports whether the message pkg.typeName has a
// normalize_*_enums function: it, or a message it reaches through its
// message fields and map values, has an enum field or map value outside spec, a
// (spec.json_aliases) field, or a field whose JSON null it removes
// (rustNullFields). A message with no generated helpers (rustHelpersGenerated)
// has none. The walk's seen set only stops cycles: a type
// is either reachable or not, so its answer is the same from any field and
// is memoized in needs.
func needsNormalization(pkg, typeName string, protoByPkg map[string]model.ProtoFile, needs map[string]bool) bool {
	key := pkg + "." + typeName
	if v, ok := needs[key]; ok {
		return v
	}
	v := reachesNormalization(pkg, typeName, protoByPkg, map[string]bool{})
	needs[key] = v
	return v
}

func reachesNormalization(pkg, typeName string, protoByPkg map[string]model.ProtoFile, seen map[string]bool) bool {
	key := pkg + "." + typeName
	if seen[key] || !rustHelpersGenerated(protoByPkg[pkg]) {
		return false
	}
	seen[key] = true
	msg := findMessage(pkg, typeName, protoByPkg)
	if msg == nil {
		return false
	}
	if len(rustJsonAliases(*msg)) > 0 || len(rustNullFields(*msg)) > 0 {
		return true
	}
	for _, field := range msg.Fields {
		typ, fieldPkg, isEnum, isMessage := field.Type, field.TypePackage, field.IsEnum, field.IsMessage && !field.IsMap
		if field.IsMap {
			typ, fieldPkg, isEnum, isMessage = field.MapValueType, field.MapValueTypePackage, field.MapValueIsEnum, field.MapValueIsMessage
		}
		if fieldPkg == "" {
			fieldPkg = pkg
		}
		// Spec enums are skipped as collectEnumInfo skips them.
		if isEnum && fieldPkg != "spec" {
			return true
		}
		if isMessage && reachesNormalization(fieldPkg, typ, protoByPkg, seen) {
			return true
		}
	}
	return false
}

// findMessage looks up a message by package name and type name across all parsed protos.
func findMessage(pkg, typeName string, protoByPkg map[string]model.ProtoFile) *model.Message {
	pf, ok := protoByPkg[pkg]
	if !ok {
		return nil
	}
	for i := range pf.Messages {
		if pf.Messages[i].Name == typeName {
			return &pf.Messages[i]
		}
	}
	return nil
}

func generateMessageSerialization(b *strings.Builder, msg model.Message, currentPf model.ProtoFile, protoByPkg map[string]model.ProtoFile, needs map[string]bool) error {
	typeName := toProstTypeName(msg.Name)

	// Collect enum field info for normalization
	enumFields, messageFields := collectEnumInfo(msg, currentPf.Package, protoByPkg, needs)
	aliases := rustJsonAliases(msg)
	nullFields := rustNullFields(msg)
	checkFields, checkMessages, textFields := rustChecks(msg, protoByPkg, currentPf.Package)

	data := rustSerializationData{
		TypeName:           typeName,
		SnakeName:          strutil.ToSnakeCase(typeName),
		NeedsNormalization: len(enumFields) > 0 || len(messageFields) > 0 || len(aliases) > 0 || len(nullFields) > 0 || len(checkFields) > 0 || len(checkMessages) > 0 || len(textFields) > 0,
		EnumFields:         enumFields,
		MessageFields:      messageFields,
		NullFields:         nullFields,
		Aliases:            aliases,
		Spellings:          rustJsonSpellings(msg),
		CheckFields:        checkFields,
		CheckMessages:      checkMessages,
		TextFields:         textFields,
	}

	typeFS, err := fs.Sub(templates.FS, "rust/types")
	if err != nil {
		return err
	}

	funcMap := tmplutil.BaseFuncMap()
	result, err := tmplutil.ExecuteTemplate(typeFS, "serialization.rs.tmpl", funcMap, data)
	if err != nil {
		return err
	}

	b.Write(result)
	return nil
}

// Note: strutil.ToSnakeCase is defined in stateclient_gen.go

// toProstTypeName converts proto message names to Rust/prost naming conventions.
// Prost uses heck 0.5's to_upper_camel_case. The algorithm tracks a word "mode"
// (Boundary/Lowercase/Uppercase) where digits are transparent (they preserve the
// previous mode). Word boundaries fire on:
//
//  1. mode==Lowercase && next is uppercase  (e.g. "eS" in "ServiceS2S")
//  2. mode==Uppercase && c is uppercase && next is lowercase  (e.g. "An" in "SAnnotation")
//
// Each word is then title-cased (first char upper, rest lower; digits unchanged).
//
// Examples: MTLSConfig → MtlsConfig, HTTPSConfig → HttpsConfig,
//
//	ServiceS2SAnnotation → ServiceS2sAnnotation, X509Cert → X509Cert
func toProstTypeName(protoName string) string {
	runes := []rune(protoName)
	n := len(runes)
	if n == 0 {
		return ""
	}

	const (
		modeBoundary  = 0
		modeLowercase = 1
		modeUppercase = 2
	)

	// Collect word boundaries, then capitalize each word.
	var words []string
	mode := modeBoundary
	init := 0

	for i := 0; i < n; i++ {
		c := runes[i]

		if i+1 < n {
			next := runes[i+1]

			// Compute what mode becomes after this character.
			// Digits are transparent — they keep the previous mode.
			nextMode := mode
			if c >= 'a' && c <= 'z' {
				nextMode = modeLowercase
			} else if c >= 'A' && c <= 'Z' {
				nextMode = modeUppercase
			}

			// Rule 1: mode is lowercase (possibly through digits) and next is uppercase
			if nextMode == modeLowercase && next >= 'A' && next <= 'Z' {
				words = append(words, string(runes[init:i+1]))
				init = i + 1
				mode = modeBoundary
				continue
			}

			// Rule 2: mode is uppercase, current char IS uppercase, next is lowercase
			if mode == modeUppercase && c >= 'A' && c <= 'Z' && next >= 'a' && next <= 'z' {
				if init < i {
					words = append(words, string(runes[init:i]))
				}
				init = i
				mode = modeBoundary
				continue
			}

			mode = nextMode
		}
	}

	// Trailing word
	if init < n {
		words = append(words, string(runes[init:]))
	}

	// Title-case each word: first letter uppercase, rest lowercase.
	// Digits pass through unchanged.
	var result strings.Builder
	for _, word := range words {
		first := true
		for _, r := range word {
			if first && r >= 'a' && r <= 'z' {
				result.WriteRune(r - 'a' + 'A')
				first = false
			} else if !first && r >= 'A' && r <= 'Z' {
				result.WriteRune(r - 'A' + 'a')
			} else {
				if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
					first = false
				}
				result.WriteRune(r)
			}
		}
	}

	return result.String()
}

// prostSnakeName returns the snake_case identifier that prost/heck derives for a
// proto type or method name. It first normalizes through toProstTypeName (the
// heck UpperCamelCase replica that produces the actual prost struct names), then
// snakes the result. This matches exactly how serialization helpers are defined
// (ToSnakeCase(toProstTypeName(...))), so references built with it always line up
// with prost-generated structs/fns and tonic-generated client methods. For names
// that are already prost-stable it is identical to ToSnakeCase(name); it only
// diverges for digit-acronym sequences like "P2S" (→ "p2s", not "p2_s").
func prostSnakeName(name string) string {
	return strutil.ToSnakeCase(toProstTypeName(name))
}

// writeSerializationTestContent writes serialization test functions into the combined test module (no #[cfg(test)] wrapper)
func writeSerializationTestContent(b *strings.Builder, msg model.Message) {
	generateSerializationTestsForMessage(b, msg)
}

// generateSerializationTestsForMessage generates serialization tests for a single message
func generateSerializationTestsForMessage(b *strings.Builder, msg model.Message) {
	typeName := toProstTypeName(msg.Name)

	data := rustSerializationData{
		TypeName:  typeName,
		SnakeName: strutil.ToSnakeCase(typeName),
	}

	typeFS, err := fs.Sub(templates.FS, "rust/types")
	if err != nil {
		fmt.Fprintf(b, "// ERROR loading template FS: %s\n", err)
		return
	}

	funcMap := tmplutil.BaseFuncMap()
	result, err := tmplutil.ExecuteTemplate(typeFS, "serialization_test.rs.tmpl", funcMap, data)
	if err != nil {
		fmt.Fprintf(b, "// ERROR executing serialization test template: %s\n", err)
		return
	}

	b.Write(result)
}
