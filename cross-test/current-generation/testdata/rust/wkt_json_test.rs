// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the well-known-type fixture (cross-test/proto-wkt).
// NOT generated: run.sh copies this file into the generated crate's tests/
// directory and runs it with the root crate's `cargo test --tests`.
//
// What it pins (AP-21, tacplus#1295): a JSON null map value or repeated
// element of a well-known type is decided as protojson decides it in Go and
// JsonFormat in Java: a Timestamp, Duration or wrapper null fails the read, and
// a google.protobuf.Value null is kept as a null value, not dropped. Go's
// generated helpers do not compile a map-valued well-known type yet (#1155).

use wkt_model::types::wkt::wktprobe::*;

#[test]
fn a_null_well_known_type_map_value_fails_unless_it_is_a_value() {
    for json in [
        r#"{"stamps":{"a":null}}"#,
        r#"{"spans":{"a":null}}"#,
        r#"{"limits":{"a":null}}"#,
        r#"{"seenAt":[null]}"#,
    ] {
        if let Ok(got) = well_known_probe_from_json(json.as_bytes()) {
            panic!("{json} was read as {got:?}");
        }
    }

    let json = r#"{"values":{"a":null,"b":1}}"#;
    let got = well_known_probe_from_json(json.as_bytes()).unwrap_or_else(|e| panic!("{json} failed: {e}"));
    assert_eq!(got.values.len(), 2, "{json} gave {got:?}");
    // A kind that is set and written as null is NULL_VALUE: every other kind
    // writes a non-null JSON value, and an unset kind would also write null.
    assert!(got.values["a"].kind.is_some(), "{json} gave {got:?}");
    assert_eq!(serde_json::to_value(&got.values["a"]).unwrap(), serde_json::Value::Null, "{json} gave {got:?}");
}

// An integer wrapper in a list or a map reads from a string, as a singular one
// does and as Java's JsonFormat printer writes an Int64Value, with the text
// held to the integer grammar (AP-21, tacplus#1295).
#[test]
fn integer_wrappers_in_a_list_or_a_map_read_from_a_string() {
    let json = r#"{"counts":["7",-3],"limits":{"a":"9","b":5}}"#;
    let got = well_known_probe_from_json(json.as_bytes()).unwrap_or_else(|e| panic!("{json} failed: {e}"));
    assert_eq!(got.counts, vec![7, -3], "{json} gave {got:?}");
    assert_eq!((got.limits.get("a").copied(), got.limits.get("b").copied()), (Some(9), Some(5)), "{json} gave {got:?}");
    for json in [r#"{"counts":["+7"]}"#, r#"{"counts":["1e2"]}"#, r#"{"limits":{"a":"007"}}"#, r#"{"limits":{"a":"-0"}}"#] {
        if let Ok(got) = well_known_probe_from_json(json.as_bytes()) {
            panic!("{json} was read as {got:?}");
        }
    }
}

// The other wrappers in a list, a map and a oneof read as protojson reads
// them: a DoubleValue or FloatValue from a number or a string in number
// grammar, in range; a BoolValue from a JSON boolean; a StringValue from a
// JSON string (AP-21, tacplus#1295).
#[test]
fn other_wrappers_in_a_list_a_map_or_a_oneof_read_as_protojson_reads_them() {
    let json = r#"{"amounts":["1.5",2],"flags":{"a":true,"b":false},"fractions":{"x":"0.25"},"until_label":"soon"}"#;
    let got = well_known_probe_from_json(json.as_bytes()).unwrap_or_else(|e| panic!("{json} failed: {e}"));
    assert_eq!(got.amounts, vec![1.5, 2.0], "{json} gave {got:?}");
    assert_eq!((got.flags.get("a").copied(), got.flags.get("b").copied()), (Some(true), Some(false)), "{json} gave {got:?}");
    assert_eq!(got.fractions.get("x").copied(), Some(0.25), "{json} gave {got:?}");
    assert_eq!(got.until, Some(well_known_probe::Until::UntilLabel("soon".to_string())), "{json} gave {got:?}");
    for json in [
        r#"{"amounts":["+1"]}"#,
        r#"{"amounts":[true]}"#,
        r#"{"flags":{"a":"true"}}"#,
        r#"{"fractions":{"x":"1e39"}}"#,
        r#"{"fractions":{"x":3.4028236e38}}"#,
        r#"{"until_label":5}"#,
    ] {
        if let Ok(got) = well_known_probe_from_json(json.as_bytes()) {
            panic!("{json} was read as {got:?}");
        }
    }
}
