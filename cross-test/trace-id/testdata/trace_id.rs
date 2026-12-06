// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// The rust leg of the trace-id gate (issue #265): the generated validation of
// TraceIdRequest and TraceIdResponse against
// cross-test/fixtures/trace_id_vectors.json. run.sh builds this file as the
// trace-id-rust binary and passes the fixture path as its argument.

use std::process::exit;

use serde_json::Value;
use traceidclient_model_types::traceid::traceidclient::{TraceIdRequest, TraceIdResponse};

// Checks one validation outcome against the case's expect: ok is no error;
// otherwise an error naming trace_id and the reason, without the value.
fn check(what: &str, value: &str, expect: &str, got: Result<(), String>) -> Option<String> {
    match (expect, got) {
        ("ok", Ok(())) => None,
        ("ok", Err(e)) => Some(format!("{}: expected ok, got {}", what, e)),
        (_, Ok(())) => Some(format!("{}: expected {:?}, but it validated", what, expect)),
        (_, Err(e)) => {
            if !e.contains("trace_id") || !e.contains(expect) {
                Some(format!("{}: expected a trace_id refusal with {:?}, got {}", what, expect, e))
            } else if !value.is_empty() && e.contains(value) {
                Some(format!("{}: the refusal contains the value", what))
            } else {
                None
            }
        }
    }
}

fn main() {
    let path = match std::env::args().nth(1) {
        Some(p) => p,
        None => {
            eprintln!("usage: trace-id-rust <fixture.json>");
            exit(2);
        }
    };
    let data = std::fs::read_to_string(&path).unwrap_or_else(|e| {
        eprintln!("read fixture {}: {}", path, e);
        exit(2);
    });
    let v: Value = serde_json::from_str(&data).unwrap_or_else(|e| {
        eprintln!("parse fixture: {}", e);
        exit(2);
    });

    let cases = v["cases"].as_array().expect("fixture cases is a list");
    let mut failures: Vec<String> = Vec::new();
    let mut accepted = 0;
    for c in cases {
        let name = c["name"].as_str().unwrap_or_default();
        let value = c["value"].as_str().unwrap_or_default();
        let expect = c["expect"].as_str().unwrap_or_default();
        if !matches!(expect, "ok" | "wrong length" | "invalid character" | "low entropy") {
            failures.push(format!("{}: unknown expect {:?}", name, expect));
            continue;
        }
        let req = TraceIdRequest { name: "n".into(), trace_id: value.into(), ..Default::default() };
        let resp = TraceIdResponse { name: "n".into(), trace_id: value.into(), ..Default::default() };
        let outcomes = [
            (format!("{} (TraceIdRequest)", name), req.validate()),
            (format!("{} (TraceIdResponse)", name), resp.validate()),
        ];
        let mut ok = true;
        for (what, got) in outcomes {
            if let Some(f) = check(&what, value, expect, got) {
                failures.push(f);
                ok = false;
            }
        }
        if ok && expect == "ok" {
            accepted += 1;
        }
    }

    for f in &failures {
        println!("FAIL {}", f);
    }
    println!("trace-id rust: {} cases, {} accepted", cases.len(), accepted);
    if !failures.is_empty() {
        exit(1);
    }
}
