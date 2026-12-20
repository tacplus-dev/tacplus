// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the shared JSON decoding fixture (AP-21, tacplus#1295).
// NOT generated: run.sh copies this file and json_decode_cases.json into the
// generated crate's tests/ directory and runs it with the root crate's
// `cargo test --tests`.
//
// What it pins: decode_probe_from_json accepts and refuses every input of
// json_decode_cases.json as Go's and Java's generated decoders do, the
// "undefined" placeholder that Java and Rust's Display wrote for a value with
// no name included. Rust's to_json writes proto names, the zero value's too,
// and refuses a value its schema does not declare rather than write a
// placeholder.

use proto_model::types::common2::user::*;
use serde_json::{json, Map, Value};

const CASES: &str = include_str!("json_decode_cases.json");

// fl is a float as the view states it: a number, or for NaN and the
// infinities the string proto3 JSON writes. An f32 is widened exactly.
fn fl(f: f64) -> Value {
    if f.is_nan() {
        json!("NaN")
    } else if f.is_infinite() {
        json!(if f > 0.0 { "Infinity" } else { "-Infinity" })
    } else if f.fract() == 0.0 && f.abs() < 1e15 {
        json!(f as i64) // as the case file writes an integral number
    } else {
        json!(f)
    }
}

// input is the case's input: its raw text when it has one (a spelling the
// case file's own JSON cannot keep, such as a duplicate key), else its json.
fn input(c: &Value) -> String {
    match c.get("text") {
        Some(t) => t.as_str().unwrap().to_string(),
        None => c["json"].to_string(),
    }
}

// The language-neutral view json_decode_cases.json states.
fn view(p: &DecodeProbe) -> Value {
    let mut v = Map::new();
    if p.shade != 0 {
        v.insert("shade".into(), json!(p.shade));
    }
    if !p.shades.is_empty() {
        v.insert("shades".into(), json!(p.shades));
    }
    if let Some(t) = &p.tag {
        v.insert("tag".into(), json!(t.shade));
    }
    if !p.tags.is_empty() {
        v.insert("tags".into(), Value::Array(p.tags.iter().map(|t| json!(t.shade)).collect()));
    }
    if !p.tag_map.is_empty() {
        v.insert("tag_map".into(), Value::Object(p.tag_map.iter().map(|(k, t)| (k.clone(), json!(t.shade))).collect()));
    }
    if let Some(decode_probe::Pick::PickedTag(t)) = &p.pick {
        v.insert("picked_tag".into(), json!(t.shade));
    }
    if let Some(decode_probe::Pick::PickedCount(n)) = &p.pick {
        v.insert("picked_count".into(), json!(n));
    }
    if let Some(decode_probe::Pick::PickedOn(b)) = &p.pick {
        v.insert("picked_on".into(), json!(b));
    }
    if !p.labels.is_empty() {
        v.insert("labels".into(), json!(p.labels));
    }
    if !p.counts.is_empty() {
        v.insert("counts".into(), Value::Object(p.counts.iter().map(|(k, c)| (k.to_string(), json!(c))).collect()));
    }
    if p.count != 0 {
        v.insert("count".into(), json!(p.count));
    }
    if !p.shade_map.is_empty() {
        v.insert("shade_map".into(), Value::Object(p.shade_map.iter().map(|(k, s)| (k.clone(), json!(s))).collect()));
    }
    if !p.note.is_empty() {
        v.insert("note".into(), json!(p.note));
    }
    if p.size != 0 {
        v.insert("size".into(), json!(p.size));
    }
    if p.big != 0 {
        v.insert("big".into(), json!(p.big));
    }
    if p.on {
        v.insert("on".into(), json!(true));
    }
    if !p.blob.is_empty() {
        v.insert("blob".into(), json!(p.blob));
    }
    if p.ratio != 0.0 {
        v.insert("ratio".into(), fl(p.ratio as f64));
    }
    if let Some(n) = p.maybe {
        v.insert("maybe".into(), json!(n));
    }
    if !p.shade_by_flag.is_empty() {
        v.insert("shade_by_flag".into(), Value::Object(p.shade_by_flag.iter().map(|(k, s)| (k.to_string(), json!(s))).collect()));
    }
    if p.weight != 0.0 {
        v.insert("weight".into(), fl(p.weight));
    }
    for (k, n) in [("small", json!(p.small)), ("zig32", json!(p.zig32)), ("zig64", json!(p.zig64)), ("fix32", json!(p.fix32)),
        ("fix64", json!(p.fix64)), ("sfix32", json!(p.sfix32)), ("sfix64", json!(p.sfix64))] {
        if n != json!(0) {
            v.insert(k.into(), n);
        }
    }
    for (k, a) in [("rep_int32", json!(p.rep_int32)), ("rep_int64", json!(p.rep_int64)), ("rep_uint32", json!(p.rep_uint32)),
        ("rep_uint64", json!(p.rep_uint64)), ("rep_bool", json!(p.rep_bool))] {
        if a != json!([]) {
            v.insert(k.into(), a);
        }
    }
    if !p.rep_float.is_empty() {
        v.insert("rep_float".into(), Value::Array(p.rep_float.iter().map(|x| fl(*x as f64)).collect()));
    }
    if !p.rep_double.is_empty() {
        v.insert("rep_double".into(), Value::Array(p.rep_double.iter().map(|x| fl(*x)).collect()));
    }
    if !p.rep_bytes.is_empty() {
        v.insert("rep_bytes".into(), json!(p.rep_bytes));
    }
    if !p.by_int64.is_empty() {
        v.insert("by_int64".into(), Value::Object(p.by_int64.iter().map(|(k, x)| (k.to_string(), json!(x))).collect()));
    }
    if !p.by_uint32.is_empty() {
        v.insert("by_uint32".into(), Value::Object(p.by_uint32.iter().map(|(k, x)| (k.to_string(), json!(x))).collect()));
    }
    if !p.by_uint64.is_empty() {
        v.insert("by_uint64".into(), Value::Object(p.by_uint64.iter().map(|(k, x)| (k.to_string(), fl(*x))).collect()));
    }
    if !p.by_bool.is_empty() {
        v.insert("by_bool".into(), Value::Object(p.by_bool.iter().map(|(k, x)| (k.to_string(), json!(x))).collect()));
    }
    if !p.by_fix32.is_empty() {
        v.insert("by_fix32".into(), Value::Object(p.by_fix32.iter().map(|(k, x)| (k.to_string(), json!(x))).collect()));
    }
    if !p.by_fix64.is_empty() {
        v.insert("by_fix64".into(), Value::Object(p.by_fix64.iter().map(|(k, x)| (k.to_string(), json!(x))).collect()));
    }
    if !p.by_zig32.is_empty() {
        v.insert("by_zig32".into(), Value::Object(p.by_zig32.iter().map(|(k, x)| (k.to_string(), fl(*x as f64))).collect()));
    }
    if !p.by_name.is_empty() {
        v.insert("by_name".into(), Value::Object(p.by_name.iter().map(|(k, x)| (k.clone(), json!(x))).collect()));
    }
    if !p.notes.is_empty() {
        v.insert("notes".into(), json!(p.notes));
    }
    if !p.keyed_note.is_empty() {
        v.insert("keyed_note".into(), json!(p.keyed_note));
    }
    if !p.alias_note.is_empty() {
        v.insert("alias_note".into(), json!(p.alias_note));
    }
    if let Some(x) = &p.maybe_note {
        v.insert("maybe_note".into(), json!(x));
    }
    if let Some(x) = p.maybe_on {
        v.insert("maybe_on".into(), json!(x));
    }
    if let Some(x) = p.maybe_weight {
        v.insert("maybe_weight".into(), fl(x));
    }
    if let Some(x) = p.maybe_shade {
        v.insert("maybe_shade".into(), json!(x));
    }
    if let Some(decode_probe::Pick::PickedNote(x)) = &p.pick {
        v.insert("picked_note".into(), json!(x));
    }
    if let Some(decode_probe::Pick::PickedWeight(x)) = &p.pick {
        v.insert("picked_weight".into(), fl(*x));
    }
    if let Some(decode_probe::Pick::PickedBlob(x)) = &p.pick {
        v.insert("picked_blob".into(), json!(x));
    }
    if let Some(t) = &p.at {
        v.insert("at".into(), json!([t.seconds, t.nanos]));
    }
    if let Some(d) = &p.span {
        v.insert("span".into(), json!([d.seconds, d.nanos]));
    }
    if let Some(n) = p.limit {
        v.insert("limit".into(), json!(n));
    }
    if p.alias_count != 0 {
        v.insert("alias_count".into(), json!(p.alias_count));
    }
    if p.alias_ratio != 0.0 {
        v.insert("alias_ratio".into(), fl(p.alias_ratio as f64));
    }
    if let Some(k) = &p.alias_keyed {
        let mut m = Map::new();
        if !k.by_id.is_empty() {
            m.insert("by_id".into(), Value::Object(k.by_id.iter().map(|(id, x)| (id.to_string(), json!(x))).collect()));
        }
        if k.n != 0 {
            m.insert("n".into(), json!(k.n));
        }
        if !k.data.is_empty() {
            m.insert("data".into(), json!(k.data.to_vec()));
        }
        v.insert("alias_keyed".into(), Value::Object(m));
    }
    if let Some(x) = p.flag_value {
        v.insert("flag_value".into(), json!(x));
    }
    if let Some(x) = &p.text_value {
        v.insert("text_value".into(), json!(x));
    }
    if let Some(x) = p.amount_value {
        v.insert("amount_value".into(), fl(x));
    }
    if let Some(x) = p.fraction_value {
        v.insert("fraction_value".into(), fl(x as f64));
    }
    if let Some(x) = &p.extra {
        v.insert("extra".into(), serde_json::to_value(x).unwrap());
    }
    Value::Object(v)
}

#[test]
fn decode_probe_agrees_with_the_shared_json_cases() {
    let cases: Value = serde_json::from_str(CASES).unwrap();
    let accept = cases["accept"].as_array().unwrap();
    let reject = cases["reject"].as_array().unwrap();
    assert!(!accept.is_empty() && !reject.is_empty(), "json_decode_cases.json holds no cases");
    let mut failures = Vec::new();
    for c in accept {
        let input = input(c);
        match decode_probe_from_json(input.as_bytes()) {
            Ok(got) if view(&got) == c["want"] => {}
            Ok(got) => failures.push(format!("accept {}: {} gave {}, want {}", c["name"], input, view(&got), c["want"])),
            Err(e) => failures.push(format!("accept {}: {} failed: {}", c["name"], input, e)),
        }
    }
    for c in reject {
        let input = input(c);
        // A panic is a failure, not a refusal: the read must return an error.
        match std::panic::catch_unwind(|| decode_probe_from_json(input.as_bytes())) {
            Ok(Ok(got)) => failures.push(format!("reject {}: {} was read as {}", c["name"], input, view(&got))),
            Ok(Err(_)) => {}
            Err(_) => failures.push(format!("reject {}: {} panicked", c["name"], input)),
        }
    }
    assert!(failures.is_empty(), "{}", failures.join("\n"));
}

// Bytes that are not UTF-8 fail, as Go's reader fails them (Java reads a
// String, so it never sees them).
#[test]
fn decode_probe_from_json_refuses_invalid_utf8() {
    assert!(decode_probe_from_json(b"{\"note\": \"\xff\"}").is_err(), "invalid UTF-8 was read");
}

// A quoted integer of a million digits is refused, and quickly: Java parsed
// one with BigDecimal, whose cost grows with the square of its length. The
// bound is loose; a linear read takes milliseconds.
#[test]
fn decode_probe_from_json_refuses_a_long_digit_string_quickly() {
    let digits = format!("1{}", "0".repeat(999_999));
    for field in ["count", "size", "big", "small", "limit", "alias_count"] {
        let start = std::time::Instant::now();
        let json = format!("{{\"{field}\":\"{digits}\"}}");
        assert!(decode_probe_from_json(json.as_bytes()).is_err(), "{field}: a million-digit integer was read");
        assert!(start.elapsed() < std::time::Duration::from_secs(2), "{field}: refusing a million-digit integer took {:?}", start.elapsed());
    }
    // A float's text is read in time linear in its length too.
    for field in ["ratio", "weight", "amount_value", "fraction_value"] {
        let start = std::time::Instant::now();
        let json = format!("{{\"{field}\":\"0.{digits}\"}}");
        if let Err(e) = decode_probe_from_json(json.as_bytes()) {
            panic!("{field}: a million-digit fraction failed: {e}");
        }
        assert!(start.elapsed() < std::time::Duration::from_secs(2), "{field}: reading a million-digit fraction took {:?}", start.elapsed());
    }
    let start = std::time::Instant::now();
    let json = format!("{{\"by_int64\":{{\"{digits}\":\"a\"}}}}");
    assert!(decode_probe_from_json(json.as_bytes()).is_err(), "by_int64: a million-digit key was read");
    assert!(start.elapsed() < std::time::Duration::from_secs(2), "by_int64: refusing a million-digit key took {:?}", start.elapsed());
}

// A documented deviation (docs/USER.md): a float32 written as a JSON number
// is read through a double, as serde_json reads every number, and rounded
// again. A number whose nearest double is a float32 midpoint, but which is
// above it, so rounds to 1 here, where Go and Java read the next float32
// up. Its string form is exact in all three (json_decode_cases.json).
#[test]
fn decode_probe_from_json_rounds_a_float32_number_twice() {
    let got = decode_probe_from_json(br#"{"ratio":1.00000005960464477539062500000000001}"#).unwrap();
    assert_eq!(got.ratio, 1.0f32);
    let got = decode_probe_from_json(br#"{"ratio":"1.00000005960464477539062500000000001"}"#).unwrap();
    assert_eq!(got.ratio, 1.000_000_1_f32);
    // A FloatValue too: its number is read through a double; its string is exact.
    let got = decode_probe_from_json(br#"{"fraction_value":1.00000005960464477539062500000000001}"#).unwrap();
    assert_eq!(got.fraction_value, Some(1.0f32));
    let got = decode_probe_from_json(br#"{"fraction_value":"1.00000005960464477539062500000000001"}"#).unwrap();
    assert_eq!(got.fraction_value, Some(1.000_000_1_f32));
}

// A documented deviation (docs/USER.md): NaN and the infinities fail in a
// FloatValue or DoubleValue, which Go and Java read as protojson does. prost
// holds these wrappers as a bare float that pbjson reads from a JSON number
// only, and serde_json's numbers cannot hold NaN. A float field reads them.
#[test]
fn decode_probe_from_json_refuses_nan_in_a_float_wrapper() {
    for json in [r#"{"amount_value":"NaN"}"#, r#"{"amount_value":"Infinity"}"#, r#"{"fraction_value":"-Infinity"}"#] {
        assert!(decode_probe_from_json(json.as_bytes()).is_err(), "{json} was read");
    }
    let got = decode_probe_from_json(br#"{"weight":"NaN","ratio":"-Infinity"}"#).unwrap();
    assert!(got.weight.is_nan() && got.ratio == f32::NEG_INFINITY);
}

#[test]
fn decode_probe_to_json_round_trips_and_refuses_an_undeclared_value() {
    let msg = DecodeProbe {
        shade: DecodeShade::Dark as i32,
        shades: vec![DecodeShade::Undefined as i32, DecodeShade::Dark as i32],
        tag: Some(DecodeTag::default()),
        tags: vec![DecodeTag::default(), DecodeTag { shade: DecodeShade::Light as i32, ..Default::default() }],
        tag_map: [("a".to_string(), DecodeTag::default())].into_iter().collect(),
        pick: Some(decode_probe::Pick::PickedTag(DecodeTag { shade: DecodeShade::Light as i32, ..Default::default() })),
        shade_map: [("z".to_string(), DecodeShade::Undefined as i32), ("d".to_string(), DecodeShade::Dark as i32)].into_iter().collect(),
        size: u32::MAX,
        big: u64::MAX,
        on: true,
        blob: b"hi".to_vec(),
        ratio: -0.25,
        maybe: Some(0),
        shade_by_flag: [(true, DecodeShade::Dark as i32), (false, DecodeShade::Undefined as i32)].into_iter().collect(),
        by_uint32: [(u32::MAX, true)].into_iter().collect(),
        by_uint64: [(u64::MAX, 0.5)].into_iter().collect(),
        by_fix32: [(u32::MAX, 7)].into_iter().collect(),
        by_fix64: [(u64::MAX, u64::MAX)].into_iter().collect(),
        ..Default::default()
    };
    let out = decode_probe_to_json(&msg).unwrap();
    let text = String::from_utf8(out.clone()).unwrap();
    assert!(!text.contains("\"undefined\"") && !text.contains("\"\""), "to_json wrote a placeholder: {text}");
    let back = decode_probe_from_json(&out).unwrap_or_else(|e| panic!("from_json of to_json's own {text} failed: {e}"));
    assert_eq!(
        view(&back),
        json!({"shade": 2, "shades": [0, 2], "tag": 0, "tags": [0, 1], "tag_map": {"a": 0}, "picked_tag": 1,
            "shade_map": {"z": 0, "d": 2}, "size": 4294967295u32, "big": u64::MAX,
            "on": true, "blob": [104, 105], "ratio": -0.25, "maybe": 0, "shade_by_flag": {"true": 2, "false": 0},
            "by_uint32": {"4294967295": true}, "by_uint64": {"18446744073709551615": 0.5},
            "by_fix32": {"4294967295": 7}, "by_fix64": {"18446744073709551615": u64::MAX}}),
        "via {text}"
    );

    let unknown_singular = DecodeProbe { shade: 7, ..Default::default() };
    assert!(decode_probe_to_json(&unknown_singular).is_err(), "to_json wrote an undeclared singular enum value");
    let unknown = DecodeProbe { shades: vec![7], ..Default::default() };
    assert!(decode_probe_to_json(&unknown).is_err(), "to_json wrote an undeclared value");
    let unknown_map = DecodeProbe { shade_map: [("u".to_string(), 7)].into_iter().collect(), ..Default::default() };
    assert!(decode_probe_to_json(&unknown_map).is_err(), "to_json wrote an undeclared enum map value");

    // A oneof scalar is written when it is the member set, at zero too.
    let counted = DecodeProbe { pick: Some(decode_probe::Pick::PickedCount(0)), ..Default::default() };
    let out = decode_probe_to_json(&counted).unwrap();
    let back = decode_probe_from_json(&out).unwrap();
    assert_eq!(back.pick, counted.pick, "via {}", String::from_utf8_lossy(&out));
}
