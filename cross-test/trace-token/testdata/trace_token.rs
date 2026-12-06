// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// The rust leg of the trace-token gate (issue #265): the generated
// verify_trace_token against cross-test/fixtures/trace_token_vectors.json.
// run.sh builds this file as the trace-token-rust binary and passes the
// fixture path as its argument. Mirrors the go leg (trace_token_test.go).

use std::collections::HashMap;
use std::process::exit;

use jwk::jwk::Jwk;
use jwk::ImmutableJwk;
use serde_json::Value;
use token::{trace_caller, verify_trace_token};

fn str_field(m: &Value, k: &str) -> Option<String> {
    m.get(k).and_then(Value::as_str).map(str::to_string)
}

fn to_jwk(m: &Value) -> Jwk {
    Jwk {
        kty: str_field(m, "kty").unwrap_or_default(),
        alg: None,
        kid: str_field(m, "kid").unwrap_or_default(),
        key_use: None,
        n: str_field(m, "n"),
        e: str_field(m, "e"),
        crv: str_field(m, "crv"),
        x: str_field(m, "x"),
        y: str_field(m, "y"),
        exp: None,
        created: None,
    }
}

fn main() {
    let path = match std::env::args().nth(1) {
        Some(p) => p,
        None => {
            eprintln!("usage: trace-token-rust <fixture.json>");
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

    let mut keys: HashMap<String, ImmutableJwk> = HashMap::new();
    for m in v["jwks"].as_array().expect("fixture jwks is a list") {
        let jwk = to_jwk(m);
        let kid = jwk.kid.clone();
        let immutable = ImmutableJwk::new(jwk).unwrap_or_else(|e| {
            eprintln!("jwk {}: {}", kid, e);
            exit(2);
        });
        keys.insert(kid, immutable);
    }
    let now = v["now"].as_i64().expect("fixture now is an integer");
    let cases = v["cases"].as_array().expect("fixture cases is a list");

    let mut failures: Vec<String> = Vec::new();
    let mut accepted = 0;
    for c in cases {
        let name = c["name"].as_str().unwrap_or_default();
        let token = c["token"].as_str().unwrap_or_default();
        let expect = c["expect"].as_str().unwrap_or_default();
        let got = verify_trace_token(token, |kid| keys.get(kid), now);
        match (expect, got) {
            ("accept", Ok(claims)) => {
                let w = &c["claims"];
                if claims.id != w["trace_id"].as_str().unwrap_or_default()
                    || claims.scope != w["scope"].as_str().unwrap_or_default()
                    || claims.requester != w["requester"].as_str().unwrap_or_default()
                    || Some(claims.iat) != w["iat"].as_i64()
                    || Some(claims.exp) != w["exp"].as_i64()
                {
                    failures.push(format!("{}: claims {:?}, want {}", name, claims, w));
                }
                accepted += 1;
            }
            ("accept", Err(e)) => failures.push(format!("{}: expected accept, got {}", name, e)),
            (reason, Ok(_)) => failures.push(format!("{}: expected {:?}, but the token verified", name, reason)),
            (reason, Err(e)) => {
                let msg = e.to_string();
                if !msg.contains(&format!("trace token: {}", reason)) {
                    failures.push(format!("{}: error {:?} does not name {:?}", name, msg, reason));
                }
                if !token.is_empty() && msg.contains(token) {
                    failures.push(format!("{}: error echoes the token", name));
                }
            }
        }
    }
    let callers = v["callers"].as_array().expect("fixture callers is a list");
    for c in callers {
        let name = c["name"].as_str().unwrap_or_default();
        let header = format!("Bearer {}", c["token"].as_str().unwrap_or_default());
        let (tid, peer) = trace_caller(Some(&header));
        let (want_tid, want_peer) = (c["tid"].as_str().unwrap_or_default(), c["peer"].as_str().unwrap_or_default());
        if tid != want_tid || peer != want_peer {
            failures.push(format!("caller {}: trace_caller = ({:?}, {:?}), want ({:?}, {:?})", name, tid, peer, want_tid, want_peer));
        }
    }
    if trace_caller(None) != (String::new(), String::new()) {
        failures.push("no header: trace_caller is not empty".to_string());
    }
    for f in &failures {
        println!("FAIL: {}", f);
    }
    println!("trace-token rust: {} cases, {} accepted, {} callers", cases.len(), accepted, callers.len());
    if !failures.is_empty() {
        exit(1);
    }
}
