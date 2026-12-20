// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the record-egress HOST fixture (#163). NOT generated:
// run.sh copies this file into the generated crate's tests/ directory and runs
// it with `cargo test --test record_write_guard_test`, so it drives the REAL
// generated EgressRecordMap ValidationWrapper in-process: a fake handler behind
// it, a fake authorizer in front of it, and the record write surface's guards
// between. Twin of testdata/go/record_write_guard_test.go, case for case.
//
// What it pins, through the wrapper's own methods:
//   - durability: a write below VaultRow's LOCAL floor is refused, a write
//     naming none reaches the handler at LOCAL, a write asking for more than
//     LOCAL (an undefined number) is refused by request validation, and a
//     write the store acks
//     below that is not answered;
//   - tenant: a /tenants caller is pinned to its own tenant (stamped when
//     unset, refused when foreign), a /system peer is not, and a token that
//     still carries the retired `linked` claim (#171) is not widened by it;
//   - Apply: ops out of canonical lock order or naming one entry twice are
//     refused, each op is authorized as its single-type rpc, the handler sees
//     the highest floor, and a short answer is not returned;
//   - Update<T> (tacplus#1275): the generated record mask against the shared
//     conformance vectors (record_update_vectors.json, copied beside this
//     file), and UpdateVaultRow served by the wrapper as GetVaultRow, merge,
//     ReplaceIfUnchangedVaultRow at the revision read. Twin of
//     testdata/go/record_update_test.go.

use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use base64::Engine as _;
use egressstratum_model::s2sm::internal::grpc::servers::vservices::egressquery::egress_record_map::{
    Authorizer, EgressRecordMapHandler, ValidationWrapper,
};
use egressstratum_model::types::services::egressvault::{VaultAuditRow, VaultLabel, VaultRow};
use egressstratum_model::types::vservices::egressquery::egress_record_map_server::EgressRecordMap;
use egressstratum_model::types::vservices::egressquery::*;
use servicemanager::auth::Caller;
use tonic::{Code, Status};

const LOCAL: i32 = RecordDurability::Local as i32;
const MEMORY: i32 = RecordDurability::Memory as i32;

/// What the handler saw, and how it answers.
#[derive(Default)]
struct Seen {
    put: Option<PutVaultRowRequest>,
    del: Option<DeleteVaultRowRequest>,
    apply: Option<RecordApplyRequest>,
    ack: i32,
    /// Results Apply answers with; None answers one per op.
    results: Option<usize>,
    /// The one entry GetVaultRow and ReplaceIfUnchangedVaultRow serve.
    row: Option<VaultRow>,
    rev: i64,
    gets: usize,
    replaces: usize,
    replace: Option<ReplaceIfUnchangedVaultRowRequest>,
    /// ReplaceIfUnchangedVaultRow answers ABORTED, as after a write in between.
    conflict: bool,
    /// When set, what GetVaultRow answers whatever was asked: a store
    /// answering another entry than the one named.
    serve: Option<VaultRow>,
}

/// Implements only the write rpcs the test drives; everything else is
/// unimplemented.
struct WriteGuardHandler(Arc<Mutex<Seen>>);

fn unimpl() -> Status {
    Status::unimplemented("not driven by this test")
}

#[tonic::async_trait]
impl EgressRecordMapHandler for WriteGuardHandler {
    async fn put_vault_row(&self, _caller: Option<&Caller>, req: PutVaultRowRequest) -> Result<RecordWriteResult, Status> {
        let mut s = self.0.lock().unwrap();
        s.put = Some(req);
        Ok(RecordWriteResult { revision: 1, durability: s.ack, ..Default::default() })
    }
    async fn delete_vault_row(&self, _caller: Option<&Caller>, req: DeleteVaultRowRequest) -> Result<RecordWriteResult, Status> {
        let mut s = self.0.lock().unwrap();
        s.del = Some(req);
        Ok(RecordWriteResult { revision: 2, durability: s.ack, ..Default::default() })
    }
    async fn apply(&self, _caller: Option<&Caller>, req: RecordApplyRequest) -> Result<RecordApplyResponse, Status> {
        let mut s = self.0.lock().unwrap();
        let n = s.results.unwrap_or(req.ops.len());
        let ack = s.ack;
        s.apply = Some(req);
        Ok(RecordApplyResponse {
            results: (0..n).map(|i| RecordWriteResult { revision: i as i64 + 1, durability: ack, ..Default::default() }).collect(),
            ..Default::default()
        })
    }

    async fn create_vault_audit_row_query(&self, _c: Option<&Caller>, _r: OpenVaultAuditRowQueryRequest) -> Result<QueryHandle, Status> { Err(unimpl()) }
    async fn get_vault_audit_row_count(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<RecordCount, Status> { Err(unimpl()) }
    async fn get_vault_audit_row_sample(&self, _c: Option<&Caller>, _r: SampleVaultAuditRowRequest) -> Result<SampleVaultAuditRowResponse, Status> { Err(unimpl()) }
    async fn list_vault_audit_row(&self, _c: Option<&Caller>, _r: PullVaultAuditRowRequest, _p: collection::PageParams) -> Result<collection::Page<VaultAuditRow>, Status> { Err(unimpl()) }
    async fn delete_vault_audit_row_query(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<QueryStats, Status> { Err(unimpl()) }
    async fn get_vault_audit_row_rows(&self, _c: Option<&Caller>, _r: GetVaultAuditRowRowsRequest) -> Result<GetVaultAuditRowRowsResponse, Status> { Err(unimpl()) }
    async fn watch_vault_audit_row_changes(&self, _c: Option<&Caller>, _r: WatchVaultAuditRowChangesRequest) -> Result<collection::WatchSource<VaultAuditRow, VaultAuditRowWatchChange>, Status> { Err(unimpl()) }
    async fn get_vault_audit_row(&self, _c: Option<&Caller>, _r: GetVaultAuditRowRequest) -> Result<GetVaultAuditRowResponse, Status> { Err(unimpl()) }
    async fn insert_if_absent_vault_audit_row(&self, _c: Option<&Caller>, _r: InsertIfAbsentVaultAuditRowRequest) -> Result<RecordWriteResult, Status> { Err(unimpl()) }
    async fn create_vault_row_query(&self, _c: Option<&Caller>, _r: OpenVaultRowQueryRequest) -> Result<QueryHandle, Status> { Err(unimpl()) }
    async fn get_vault_row_count(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<RecordCount, Status> { Err(unimpl()) }
    async fn get_vault_row_sample(&self, _c: Option<&Caller>, _r: SampleVaultRowRequest) -> Result<SampleVaultRowResponse, Status> { Err(unimpl()) }
    async fn list_vault_row(&self, _c: Option<&Caller>, _r: PullVaultRowRequest, _p: collection::PageParams) -> Result<collection::Page<VaultRow>, Status> { Err(unimpl()) }
    async fn delete_vault_row_query(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<QueryStats, Status> { Err(unimpl()) }
    async fn get_vault_row_rows(&self, _c: Option<&Caller>, _r: GetVaultRowRowsRequest) -> Result<GetVaultRowRowsResponse, Status> { Err(unimpl()) }
    async fn update_vault_row_query(&self, _c: Option<&Caller>, _r: RefineVaultRowRequest) -> Result<QueryStats, Status> { Err(unimpl()) }
    async fn watch_vault_row(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<collection::WatchSource<VaultRow, VaultRowWatchChange>, Status> { Err(unimpl()) }
    async fn subscribe_vault_row_count(&self, _c: Option<&Caller>, _r: QueryHandle) -> Result<tonic::Response<std::pin::Pin<Box<dyn tokio_stream::Stream<Item = Result<RecordCount, Status>> + Send>>>, Status> { Err(unimpl()) }
    async fn watch_vault_row_changes(&self, _c: Option<&Caller>, _r: WatchVaultRowChangesRequest) -> Result<collection::WatchSource<VaultRow, VaultRowWatchChange>, Status> { Err(unimpl()) }
    async fn get_vault_row(&self, _c: Option<&Caller>, r: GetVaultRowRequest) -> Result<GetVaultRowResponse, Status> {
        let mut s = self.0.lock().unwrap();
        s.gets += 1;
        if let Some(other) = &s.serve {
            return Ok(GetVaultRowResponse { item: Some(other.clone()), revision: s.rev, ..Default::default() });
        }
        match &s.row {
            Some(row) if row.row_id == r.row_id && row.namespace == r.namespace => {
                Ok(GetVaultRowResponse { item: Some(row.clone()), revision: s.rev, ..Default::default() })
            }
            _ => Err(Status::not_found("no such entry")),
        }
    }
    async fn insert_if_absent_vault_row(&self, _c: Option<&Caller>, _r: InsertIfAbsentVaultRowRequest) -> Result<RecordWriteResult, Status> { Err(unimpl()) }
    async fn replace_if_unchanged_vault_row(&self, _c: Option<&Caller>, r: ReplaceIfUnchangedVaultRowRequest) -> Result<RecordWriteResult, Status> {
        let mut s = self.0.lock().unwrap();
        s.replaces += 1;
        s.replace = Some(r.clone());
        let at = match r.expected {
            Some(replace_if_unchanged_vault_row_request::Expected::ExpectedRevision(v)) => v,
            _ => -1,
        };
        if s.conflict || at != s.rev {
            return Err(Status::aborted("changed underneath"));
        }
        s.row = r.item;
        s.rev += 1;
        Ok(RecordWriteResult { revision: s.rev, durability: r.durability, ..Default::default() })
    }
}

/// Admits every caller and refuses every full method ending in one of deny.
struct DenyAuthorizer(Vec<&'static str>);

#[tonic::async_trait]
impl Authorizer for DenyAuthorizer {
    async fn authorize(&self, full_method: &str, _authorization: Option<&str>) -> Result<HashMap<String, String>, Status> {
        for d in &self.0 {
            if full_method.ends_with(&format!("/{}", d)) {
                return Err(Status::permission_denied(format!("denied: {}", d)));
            }
        }
        Ok(HashMap::new())
    }
    async fn check_at_or_below(&self, _full_method: &str, _authorization: Option<&str>, _target_namespace: &str) -> Result<HashMap<String, String>, Status> {
        Ok(HashMap::new())
    }
    async fn authenticate(&self, _full_method: &str, _authorization: Option<&str>) -> Result<HashMap<String, String>, Status> {
        Ok(HashMap::new())
    }
}

/// A wrapper whose callers present a token in namespace ns. The fake authorizer
/// stands in for the verification; the wrapper re-reads the caller's claims
/// from the same header, exactly as it does behind the real one.
struct Server {
    wrapper: ValidationWrapper,
    bearer: String,
    seen: Arc<Mutex<Seen>>,
}

async fn write_guard_server(seen: &Arc<Mutex<Seen>>, ns: &str, deny: Vec<&'static str>) -> Server {
    write_guard_server_linked(seen, ns, "", deny).await
}

/// write_guard_server with a token that also carries the retired `linked`
/// claim (comma-delimited; "" for none), as a token minted before #171 may.
async fn write_guard_server_linked(seen: &Arc<Mutex<Seen>>, ns: &str, linked: &str, deny: Vec<&'static str>) -> Server {
    let wrapper = ValidationWrapper::new(Arc::new(WriteGuardHandler(seen.clone())));
    wrapper.set_authorize_func(Some(Arc::new(DenyAuthorizer(deny)))).await;
    let enc = |v: serde_json::Value| base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(v.to_string());
    let mut claims = serde_json::json!({"iss": "test", "sub": format!("spiffe://example.com{}/services/egressvault", ns), "namespace": ns});
    if !linked.is_empty() {
        claims["linked"] = serde_json::Value::String(linked.to_string());
    }
    let bearer = format!("Bearer {}.{}.sig", enc(serde_json::json!({"typ": "JWT", "alg": "EdDSA"})), enc(claims));
    Server { wrapper, bearer, seen: seen.clone() }
}

impl Server {
    fn req<T>(&self, msg: T) -> tonic::Request<T> {
        let mut r = tonic::Request::new(msg);
        r.metadata_mut().insert("authorization", self.bearer.parse().unwrap());
        r
    }
    async fn put(&self, msg: PutVaultRowRequest) -> Result<RecordWriteResult, Status> {
        self.wrapper.put_vault_row(self.req(msg)).await.map(|r| r.into_inner())
    }
    async fn delete(&self, msg: DeleteVaultRowRequest) -> Result<RecordWriteResult, Status> {
        self.wrapper.delete_vault_row(self.req(msg)).await.map(|r| r.into_inner())
    }
    async fn update(&self, msg: UpdateVaultRowRequest) -> Result<RecordWriteResult, Status> {
        self.wrapper.update_vault_row(self.req(msg)).await.map(|r| r.into_inner())
    }
    async fn apply(&self, ops: Vec<RecordOp>, durability: i32) -> Result<RecordApplyResponse, Status> {
        self.wrapper.apply(self.req(RecordApplyRequest { ops, durability, ..Default::default() })).await.map(|r| r.into_inner())
    }
}

fn vault_row(id: &str, ns: &str) -> Option<VaultRow> {
    Some(VaultRow { row_id: id.to_string(), namespace: ns.to_string(), owner: "o".to_string(), ..Default::default() })
}

fn put_req(id: &str, ns: &str) -> PutVaultRowRequest {
    PutVaultRowRequest { item: vault_row(id, ns), ..Default::default() }
}

fn put_op(id: &str) -> RecordOp {
    RecordOp { op: Some(record_op::Op::PutVaultRow(put_req(id, "/tenants/acme"))), ..Default::default() }
}

fn audit_op(seq: i64) -> RecordOp {
    RecordOp {
        op: Some(record_op::Op::InsertIfAbsentVaultAuditRow(InsertIfAbsentVaultAuditRowRequest {
            item: Some(VaultAuditRow { seq, namespace: "/tenants/acme".to_string(), owner: "o".to_string(), ..Default::default() }),
            ..Default::default()
        })),
        ..Default::default()
    }
}

fn want_code<T: std::fmt::Debug>(got: Result<T, Status>, code: Code, substr: &str) {
    match got {
        Err(s) if s.code() == code && s.message().contains(substr) => {}
        other => panic!("want {:?} containing {:?}, got {:?}", code, substr, other),
    }
}

fn seen(ack: i32) -> Arc<Mutex<Seen>> {
    Arc::new(Mutex::new(Seen { ack, ..Default::default() }))
}

#[tokio::test]
async fn record_write_guard_durability_floor() {
    let s = seen(LOCAL);
    let p = write_guard_server(&s, "/system", vec![]).await;

    let mut below = put_req("r1", "/tenants/acme");
    below.durability = MEMORY;
    want_code(p.put(below).await, Code::InvalidArgument, "below the record type's declared floor RECORD_DURABILITY_LOCAL");
    assert!(s.lock().unwrap().put.is_none(), "a write below the floor must not reach the handler");

    p.put(put_req("r1", "/tenants/acme")).await.expect("a write naming no durability must be accepted");
    assert_eq!(s.lock().unwrap().put.as_ref().unwrap().durability, LOCAL, "the handler must receive the floor");

    s.lock().unwrap().ack = MEMORY;
    want_code(p.put(put_req("r1", "/tenants/acme")).await, Code::Internal, "acked the write below the durability the request required");
    s.lock().unwrap().ack = LOCAL;
    p.put(put_req("r1", "/tenants/acme")).await.expect("a write acked at the floor is answered");
}

#[tokio::test]
async fn record_write_guard_tenant_pin() {
    let s = seen(LOCAL);
    let tenant = write_guard_server(&s, "/tenants/acme", vec![]).await;

    // A key-addressed write names its tenant beside the key; unset is stamped.
    // (A row's own tenant field is required by VaultRow, so validation refuses
    // an unset one before any pin runs.)
    tenant
        .delete(DeleteVaultRowRequest { row_id: "r1".to_string(), ..Default::default() })
        .await
        .expect("a tenant caller's unset tenant must be stamped, not refused");
    assert_eq!(tenant.seen.lock().unwrap().del.as_ref().unwrap().namespace, "/tenants/acme");
    want_code(
        tenant
            .delete(DeleteVaultRowRequest { row_id: "r1".to_string(), namespace: "/tenants/beta".to_string(), ..Default::default() })
            .await,
        Code::InvalidArgument,
        "DeleteVaultRow: namespace names a tenant other than the caller's",
    );
    tenant.put(put_req("r1", "/tenants/acme")).await.expect("a tenant caller writing its own tenant's row must pass");
    want_code(
        tenant.put(put_req("r1", "/tenants/beta")).await,
        Code::InvalidArgument,
        "PutVaultRow: item.namespace names a tenant other than the caller's",
    );

    let system = write_guard_server(&s, "/system", vec![]).await;
    system.put(put_req("r1", "/tenants/beta")).await.expect("a /system peer keeps the fleet-wide reach");
    assert_eq!(
        s.lock().unwrap().put.as_ref().unwrap().item.as_ref().unwrap().namespace,
        "/tenants/beta",
        "a /system peer's tenant must pass untouched"
    );
}

// The `linked` claim is retired (#171): a tenant caller whose token still names
// /tenants/beta in one is held to its own tenant exactly as one without.
#[tokio::test]
async fn record_write_guard_linked_claim_widens_nothing() {
    let s = seen(LOCAL);
    let tenant = write_guard_server_linked(&s, "/tenants/acme", "/tenants/beta", vec![]).await;

    tenant.put(put_req("r1", "/tenants/acme")).await.expect("a tenant caller writing its own tenant's row must pass");
    s.lock().unwrap().put = None;
    want_code(
        tenant.put(put_req("r1", "/tenants/beta")).await,
        Code::InvalidArgument,
        "PutVaultRow: item.namespace names a tenant other than the caller's",
    );
    assert!(s.lock().unwrap().put.is_none(), "a write to a tenant only the linked claim names must not reach the handler");
    want_code(
        tenant
            .delete(DeleteVaultRowRequest { row_id: "r1".to_string(), namespace: "/tenants/beta".to_string(), ..Default::default() })
            .await,
        Code::InvalidArgument,
        "DeleteVaultRow: namespace names a tenant other than the caller's",
    );
    tenant
        .delete(DeleteVaultRowRequest { row_id: "r1".to_string(), ..Default::default() })
        .await
        .expect("an unset tenant must be stamped");
    assert_eq!(s.lock().unwrap().del.as_ref().unwrap().namespace, "/tenants/acme", "stamped with the caller's own tenant");
    let foreign = RecordOp { op: Some(record_op::Op::PutVaultRow(put_req("a", "/tenants/beta"))), ..Default::default() };
    want_code(
        tenant.apply(vec![foreign], 0).await,
        Code::InvalidArgument,
        "Apply (put_vault_row): item.namespace names a tenant other than the caller's",
    );
}

#[tokio::test]
async fn record_apply_guard() {
    let s = seen(LOCAL);
    let p = write_guard_server(&s, "/system", vec![]).await;

    // egressvault.VaultAuditRow sorts before egressvault.VaultRow.
    want_code(p.apply(vec![put_op("a"), audit_op(1)], 0).await, Code::InvalidArgument, "out of canonical lock order");
    want_code(p.apply(vec![put_op("a"), put_op("a")], 0).await, Code::InvalidArgument, "ops[1] is out of canonical lock order");
    // Integer keys order numerically: 9 before 10.
    p.apply(vec![audit_op(9), audit_op(10)], 0).await.expect("integer keys order numerically");
    want_code(p.apply(vec![RecordOp::default()], 0).await, Code::InvalidArgument, "ops[0] names no operation");

    p.apply(vec![audit_op(1), put_op("a"), put_op("b")], 0).await.expect("ops in canonical order must be accepted");
    assert_eq!(
        s.lock().unwrap().apply.as_ref().unwrap().durability,
        LOCAL,
        "an Apply is acked at the highest floor its ops involve (LOCAL)"
    );
    want_code(
        p.apply(vec![put_op("a")], MEMORY).await,
        Code::InvalidArgument,
        "the request asks for a durability below egressvault.VaultRow's declared floor",
    );

    s.lock().unwrap().results = Some(1);
    want_code(p.apply(vec![put_op("a"), put_op("b")], 0).await, Code::Internal, "answered 1 results for 2 ops");
    {
        let mut g = s.lock().unwrap();
        g.results = None;
        g.ack = MEMORY;
    }
    want_code(p.apply(vec![put_op("a")], 0).await, Code::Internal, "acked ops[0] below the durability the request required");

    // Each op is authorized as its single-type rpc: Apply itself is allowed,
    // PutVaultRow is not, so an Apply carrying a Put is refused with the
    // authorizer's own answer and never reaches the handler.
    {
        let mut g = s.lock().unwrap();
        g.ack = LOCAL;
        g.apply = None;
    }
    let denied = write_guard_server(&s, "/system", vec!["PutVaultRow"]).await;
    want_code(denied.apply(vec![put_op("a")], 0).await, Code::PermissionDenied, "denied: PutVaultRow");
    assert!(
        s.lock().unwrap().apply.is_none(),
        "an Apply carrying an op its caller may not make must not reach the handler"
    );
    denied.apply(vec![audit_op(1)], 0).await.expect("an Apply whose ops the caller may all make must pass");

    // The tenant pin runs per op.
    let tenant = write_guard_server(&s, "/tenants/acme", vec![]).await;
    let foreign = RecordOp { op: Some(record_op::Op::PutVaultRow(put_req("a", "/tenants/beta"))), ..Default::default() };
    want_code(
        tenant.apply(vec![foreign], 0).await,
        Code::InvalidArgument,
        "Apply (put_vault_row): item.namespace names a tenant other than the caller's",
    );
}

fn vector_row(v: &serde_json::Value) -> VaultRow {
    if v.is_null() {
        return VaultRow::default();
    }
    serde_json::from_value(v.clone()).unwrap_or_else(|e| panic!("vector row {}: {}", v, e))
}

#[test]
fn record_update_mask_vectors() {
    let file: serde_json::Value = serde_json::from_str(include_str!("record_update_vectors.json")).unwrap();
    let cases = file["cases"].as_array().unwrap();
    assert!(!cases.is_empty(), "no vectors");
    for c in cases {
        let name = c["name"].as_str().unwrap();
        let paths: Vec<String> = c["paths"].as_array().unwrap().iter().map(|p| p.as_str().unwrap().to_string()).collect();
        let checked = VaultRow::update_mask_check(&paths);
        if let Some(want) = c["error"].as_str() {
            match checked {
                Err(e) if e.contains(want) => {}
                other => panic!("{}: want an error containing {:?}, got {:?}", name, want, other),
            }
            continue;
        }
        checked.unwrap_or_else(|e| panic!("{}: check: {}", name, e));
        let (stored, item) = (vector_row(&c["stored"]), vector_row(&c["item"]));
        let (stored_before, item_before) = (stored.clone(), item.clone());
        let got = stored.update_mask_merge(&item, &paths);
        assert_eq!(got, vector_row(&c["want"]), "{}", name);
        assert!(stored == stored_before && item == item_before, "{}: merge must not change its arguments", name);
    }
}

fn update_req(item: Option<VaultRow>, paths: &[&str]) -> UpdateVaultRowRequest {
    let mut req = UpdateVaultRowRequest { item, update_mask: Some(Default::default()), ..Default::default() };
    req.update_mask.as_mut().unwrap().paths = paths.iter().map(|p| p.to_string()).collect();
    req
}

fn update_seen() -> Arc<Mutex<Seen>> {
    Arc::new(Mutex::new(Seen {
        ack: LOCAL,
        row: Some(VaultRow { row_id: "r1".into(), namespace: "/tenants/acme".into(), owner: "o".into(), title: "a".into(), updated_at_ms: 5, ..Default::default() }),
        rev: 7,
        ..Default::default()
    }))
}

fn edit() -> Option<VaultRow> {
    Some(VaultRow { row_id: "r1".into(), namespace: "/tenants/acme".into(), owner: "o".into(), title: "b".into(), updated_at_ms: 9, ..Default::default() })
}

#[tokio::test]
async fn record_update_wrapper() {
    // Merges and writes at the revision read.
    let s = update_seen();
    let p = write_guard_server(&s, "/system", vec![]).await;
    let resp = p.update(update_req(edit(), &["title"])).await.expect("update");
    {
        let g = s.lock().unwrap();
        let r = g.replace.as_ref().unwrap();
        let item = r.item.as_ref().unwrap();
        assert_eq!((item.title.as_str(), item.updated_at_ms), ("b", 5));
        assert!(matches!(r.expected, Some(replace_if_unchanged_vault_row_request::Expected::ExpectedRevision(7))));
        assert_eq!((r.durability, resp.revision), (LOCAL, 8));
    }

    // expected_revision matching the read is accepted.
    let s = update_seen();
    let p = write_guard_server(&s, "/system", vec![]).await;
    let mut req = update_req(edit(), &["title"]);
    req.expected_revision = Some(7);
    p.update(req).await.expect("a matching expected_revision is accepted");

    // A stale expected_revision is ABORTED before any write.
    let s = update_seen();
    let p = write_guard_server(&s, "/system", vec![]).await;
    let mut req = update_req(edit(), &["title"]);
    req.expected_revision = Some(6);
    want_code(p.update(req).await, Code::Aborted, "not at expected_revision");
    assert_eq!(s.lock().unwrap().replaces, 0, "a stale expected_revision must not reach ReplaceIfUnchanged");

    // A write in between is ABORTED and not retried.
    let s = update_seen();
    s.lock().unwrap().conflict = true;
    let p = write_guard_server(&s, "/system", vec![]).await;
    want_code(p.update(update_req(edit(), &["title"])).await, Code::Aborted, "changed underneath");
    {
        let g = s.lock().unwrap();
        assert_eq!((g.gets, g.replaces), (1, 1), "Update must not retry");
    }

    // A missing entry is NOT_FOUND, never an upsert.
    let s = update_seen();
    s.lock().unwrap().row = None;
    let p = write_guard_server(&s, "/system", vec![]).await;
    want_code(p.update(update_req(edit(), &["title"])).await, Code::NotFound, "no such entry");
    assert_eq!(s.lock().unwrap().replaces, 0, "Update on a missing entry must write nothing");

    // The read is the store's: a revision that is not positive, or another
    // entry than the one named, is the store's fault, and nothing is written.
    for rev in [0, -1] {
        let s = update_seen();
        s.lock().unwrap().rev = rev;
        let p = write_guard_server(&s, "/system", vec![]).await;
        want_code(p.update(update_req(edit(), &["title"])).await, Code::Internal, "UpdateVaultRow: GetVaultRow answered revision");
        let g = s.lock().unwrap();
        assert_eq!((g.gets, g.replaces), (1, 0), "a read at revision {} must not be written", rev);
    }
    for other in [
        VaultRow { title: "a".into(), ..vault_row("r2", "/tenants/acme").unwrap() },
        VaultRow { title: "a".into(), ..vault_row("r1", "/tenants/other").unwrap() },
    ] {
        let s = update_seen();
        s.lock().unwrap().serve = Some(other.clone());
        let p = write_guard_server(&s, "/system", vec![]).await;
        want_code(p.update(update_req(edit(), &["title"])).await, Code::Internal, "UpdateVaultRow: GetVaultRow answered another entry");
        let g = s.lock().unwrap();
        assert_eq!((g.gets, g.replaces), (1, 0), "a read of another entry ({:?}) must not be written", other);
    }

    // A merged row that breaks an assert is refused before any write.
    let s = update_seen();
    s.lock().unwrap().row.as_mut().unwrap().label = Some(VaultLabel { text: "a".into(), rank: 1, ..Default::default() });
    let p = write_guard_server(&s, "/system", vec![]).await;
    want_code(p.update(update_req(edit(), &["label.text"])).await, Code::InvalidArgument, "UpdateVaultRow: the merged entry is invalid");
    {
        let g = s.lock().unwrap();
        assert_eq!((g.gets, g.replaces), (1, 0), "an invalid merged row must not be written");
    }

    // A bad mask is refused before any read.
    for paths in [&[][..], &["*"], &["nope"], &["row_id"], &["namespace"], &["tags.x"], &["label", "label.text"]] {
        let s = update_seen();
        let p = write_guard_server(&s, "/system", vec![]).await;
        want_code(p.update(update_req(edit(), paths)).await, Code::InvalidArgument, "UpdateVaultRow: update_mask");
        assert_eq!(s.lock().unwrap().gets, 0, "mask {:?} reached the store", paths);
    }

    // The tenant pin holds.
    let s = update_seen();
    let p = write_guard_server(&s, "/tenants/acme", vec![]).await;
    want_code(p.update(update_req(vault_row("r1", "/tenants/other"), &["title"])).await, Code::InvalidArgument, "names a tenant other than the caller's");
    assert_eq!(s.lock().unwrap().gets, 0, "a foreign tenant's Update reached the store");

    // The durability floor holds.
    let s = update_seen();
    let p = write_guard_server(&s, "/system", vec![]).await;
    let mut req = update_req(edit(), &["title"]);
    req.durability = MEMORY;
    want_code(p.update(req).await, Code::InvalidArgument, "below the record type's declared floor");
    assert_eq!(s.lock().unwrap().gets, 0, "a write below the floor reached the store");
}

// The RecordDurability enum is open on the wire: a number above LOCAL (3, the
// retired REMOTE, or any other) still decodes. No store delivers more than
// LOCAL (tacplus#1275). The generated request validation refuses an enum number
// the enum does not declare, so such a write is INVALID_ARGUMENT before the
// guards and the handler, on every write: unary (Put, Delete, InsertIfAbsent,
// ReplaceIfUnchanged), Apply (request and per op) and Update<T>.
#[tokio::test]
async fn record_write_guard_durability_above_local_refused() {
    let s = update_seen();
    s.lock().unwrap().ack = 3;
    let p = write_guard_server(&s, "/system", vec![]).await;
    let undefined = "durability has unknown enum value";
    for d in [3, 4] {
        let mut put = put_req("r1", "/tenants/acme");
        put.durability = d;
        want_code(p.put(put).await, Code::InvalidArgument, undefined);
        let del = DeleteVaultRowRequest { row_id: "r1".into(), namespace: "/tenants/acme".into(), durability: d, ..Default::default() };
        want_code(p.delete(del).await, Code::InvalidArgument, undefined);
        // The handler does not implement insert_if_absent_vault_row: reaching it is UNIMPLEMENTED.
        let ins = InsertIfAbsentVaultRowRequest { item: vault_row("r1", "/tenants/acme"), durability: d, ..Default::default() };
        want_code(p.wrapper.insert_if_absent_vault_row(p.req(ins)).await.map(|r| r.into_inner()), Code::InvalidArgument, undefined);
        let rep = ReplaceIfUnchangedVaultRowRequest {
            item: vault_row("r1", "/tenants/acme"),
            expected: Some(replace_if_unchanged_vault_row_request::Expected::ExpectedRevision(7)),
            durability: d,
            ..Default::default()
        };
        want_code(p.wrapper.replace_if_unchanged_vault_row(p.req(rep)).await.map(|r| r.into_inner()), Code::InvalidArgument, undefined);
        want_code(p.apply(vec![put_op("a")], d).await, Code::InvalidArgument, undefined);
        let mut op = put_op("a");
        if let Some(record_op::Op::PutVaultRow(r)) = op.op.as_mut() {
            r.durability = d;
        }
        want_code(p.apply(vec![audit_op(1), op], 0).await, Code::InvalidArgument, undefined);
        let mut upd = update_req(edit(), &["title"]);
        upd.durability = d;
        want_code(p.update(upd).await, Code::InvalidArgument, undefined);
    }
    let g = s.lock().unwrap();
    assert!(g.put.is_none() && g.del.is_none() && g.apply.is_none(), "a write asking for more than LOCAL must not reach the handler");
    assert_eq!((g.gets, g.replaces), (0, 0), "an Update asking for more than LOCAL reached the store");
}
