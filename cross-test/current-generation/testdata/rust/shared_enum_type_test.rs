// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for a message reaching one enum-bearing type from two fields.
// NOT generated: run.sh copies this file into the main fixture's tests/
// directory and runs it with the root crate's `cargo test --tests`.
//
// What it pins (#1059): common2.SharedKeyState reaches SharedKey inside record
// and again as keys. Its normalizer skipped keys, because record had reached
// SharedKey first, so a snapshot Java wrote ("kty": "OKP", the enum's
// json_return_value) failed to read. Both places now read it, and
// to_api_json writes the canonical name back in all three (keys was an integer).

use proto_model::types::common2::user::*;

#[test]
fn enum_is_read_and_written_on_every_field_reaching_its_type() {
    let back = shared_key_state_from_json(br#"{"record": {"key": {"kty": "OKP"}}, "keys": [{"kty": "OKP"}, {"kty": "SHARED_KEY_TYPE_OKP"}]}"#).unwrap();
    let okp = SharedKeyType::Okp as i32;
    assert_eq!(back.record.as_ref().unwrap().key.as_ref().unwrap().kty, okp);
    assert_eq!(back.keys.len(), 2);
    assert!(back.keys.iter().all(|k| k.kty == okp), "{:?}", back.keys);

    let api: serde_json::Value = serde_json::from_slice(&shared_key_state_to_api_json(&back).unwrap()).unwrap();
    assert_eq!(api["record"]["key"]["kty"], "SHARED_KEY_TYPE_OKP", "{api}");
    assert_eq!(api["keys"][0]["kty"], "SHARED_KEY_TYPE_OKP", "{api}");
    assert_eq!(api["keys"][1]["kty"], "SHARED_KEY_TYPE_OKP", "{api}");
}
