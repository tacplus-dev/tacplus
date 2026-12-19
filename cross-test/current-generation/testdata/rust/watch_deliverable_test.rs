// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the WATCH runtime's per-delivery check (tacplus#1303). NOT
// generated: run.sh copies this file into the record-egress fixture's generated
// crate's tests/ directory, where the root package's `cargo test --tests` runs
// it. Twin of watch_deliverable_test.go and WatchDeliverableTest.java: the same
// three cases in each language that generates the WATCH runtime.
//
// It drives the REAL generated EgressVaultApi ValidationWrapper's
// watch_vault_rows and its shared replay ring in-process, behind a fake handler
// whose WatchSource carries a deliverable check the test flips:
//   - no check: every change is delivered;
//   - a change already in the ring that stops being deliverable is not replayed
//     to a resuming watcher: that watcher gets the relist signal (OUT_OF_RANGE)
//     instead, while a connected watcher goes on receiving later changes;
//   - a change that stops being deliverable while its frame waits, queued but
//     not yet pulled by the transport, is not delivered: the watcher gets the
//     relist signal.

use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use base64::Engine as _;
use egressvault_model::s2sm::internal::grpc::servers::services::egressvault::egress_vault_api::{
    Authorizer, EgressVaultApiHandler, ValidationWrapper,
};
use egressvault_model::types::services::egressvault::egress_vault_api_server::EgressVaultApi;
use egressvault_model::types::services::egressvault::*;
use servicemanager::auth::Caller;
use tokio::sync::mpsc;
use tokio_stream::StreamExt;
use tonic::{Code, Status};

const NAMESPACE: &str = "/tenants/acme";
const SUBJECT: &str = "spiffe://example.com/tenants/acme/services/egressvault";

type Frames = std::pin::Pin<Box<dyn tokio_stream::Stream<Item = Result<VaultWatchEvent, Status>> + Send>>;

/// One scope's store: a live feed the test pushes changes into, and the
/// revisions no longer deliverable.
struct Plane {
    scope: String,
    check: bool,
    feed: Mutex<Option<mpsc::UnboundedReceiver<Result<VaultWatchChange, Status>>>>,
    expired: Arc<Mutex<HashSet<i64>>>,
}

fn unimpl() -> Status {
    Status::unimplemented("not driven by this test")
}

#[tonic::async_trait]
impl EgressVaultApiHandler for Plane {
    async fn get_vault_row_summary(&self, _c: Option<&Caller>, _r: GetVaultRowSummaryRequest) -> Result<GetVaultRowSummaryResponse, Status> { Err(unimpl()) }
    async fn get_vault_secret_material(&self, _c: Option<&Caller>, _r: GetVaultSecretMaterialRequest) -> Result<GetVaultSecretMaterialResponse, Status> { Err(unimpl()) }
    async fn get_vault_status(&self, _c: Option<&Caller>, _r: VaultStatusRequest) -> Result<VaultStatusResponse, Status> { Err(unimpl()) }
    async fn create_vault_note(&self, _c: Option<&Caller>, _r: CreateVaultNoteRequest) -> Result<CreateVaultNoteResponse, Status> { Err(unimpl()) }
    async fn list_vault_rows_paged(&self, _c: Option<&Caller>, _r: VaultPageRequest, _p: collection::PageParams) -> Result<collection::Page<VaultRow>, Status> { Err(unimpl()) }
    async fn watch_vault_rows(&self, _c: Option<&Caller>, _r: VaultWatchRequest) -> Result<collection::WatchSource<VaultRow, VaultWatchChange>, Status> {
        // The hub opens the feed for the first watcher of the scope only.
        let feed = self.feed.lock().unwrap().take();
        let deliverable: Option<collection::Deliverable<VaultWatchChange>> = if self.check {
            let expired = self.expired.clone();
            Some(Arc::new(move |c: &VaultWatchChange| !expired.lock().unwrap().contains(&c.revision)))
        } else {
            None
        };
        Ok(collection::WatchSource {
            scope: self.scope.clone(),
            snapshot: Box::pin(tokio_stream::empty()),
            revision: 0,
            changes: Box::new(move || match feed {
                Some(rx) => Box::pin(tokio_stream::wrappers::UnboundedReceiverStream::new(rx)) as collection::WatchStream<VaultWatchChange>,
                None => Box::pin(tokio_stream::empty()),
            }),
            deliverable,
        })
    }
}

/// Admits every caller: the wrapper reads the caller's claims from the header.
struct Admit;

#[tonic::async_trait]
impl Authorizer for Admit {
    async fn authorize(&self, _m: &str, _a: Option<&str>) -> Result<HashMap<String, String>, Status> {
        Ok(HashMap::new())
    }
    async fn check_at_or_below(&self, _m: &str, _a: Option<&str>, _t: &str) -> Result<HashMap<String, String>, Status> {
        Ok(HashMap::new())
    }
    async fn authenticate(&self, _m: &str, _a: Option<&str>) -> Result<HashMap<String, String>, Status> {
        Ok(HashMap::new())
    }
}

struct Server {
    wrapper: ValidationWrapper,
    feed: mpsc::UnboundedSender<Result<VaultWatchChange, Status>>,
    expired: Arc<Mutex<HashSet<i64>>>,
}

async fn server(scope: &str, check: bool) -> Server {
    let (tx, rx) = mpsc::unbounded_channel();
    let expired = Arc::new(Mutex::new(HashSet::new()));
    let plane = Plane { scope: scope.to_string(), check, feed: Mutex::new(Some(rx)), expired: expired.clone() };
    let wrapper = ValidationWrapper::new(Arc::new(plane));
    wrapper.set_authenticate_func(Some(Arc::new(Admit))).await;
    Server { wrapper, feed: tx, expired }
}

impl Server {
    async fn watch_from(&self, from_revision: i64) -> Frames {
        let enc = |v: serde_json::Value| base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(v.to_string());
        let claims = serde_json::json!({"iss": "test", "sub": SUBJECT, "namespace": NAMESPACE});
        let bearer = format!("Bearer {}.{}.sig", enc(serde_json::json!({"typ": "JWT", "alg": "EdDSA"})), enc(claims));
        let mut r = tonic::Request::new(VaultWatchRequest { from_revision, ..Default::default() });
        r.metadata_mut().insert("authorization", bearer.parse().unwrap());
        self.wrapper.watch_vault_rows(r).await.expect("watch opens").into_inner()
    }
    fn publish(&self, revision: i64) {
        let row = VaultRow { row_id: "row".to_string(), namespace: NAMESPACE.to_string(), owner: SUBJECT.to_string(), ..Default::default() };
        self.feed.send(Ok(VaultWatchChange { item: Some(row), revision, ..Default::default() })).expect("feed open");
    }
    fn expire(&self, revision: i64) {
        self.expired.lock().unwrap().insert(revision);
    }
}

async fn next(s: &mut Frames, what: &str) -> Option<Result<VaultWatchEvent, Status>> {
    tokio::time::timeout(Duration::from_secs(10), s.next()).await.unwrap_or_else(|_| panic!("{}: nothing within 10s", what))
}

async fn want_snapshot_done(s: &mut Frames) {
    match next(s, "snapshot_done").await {
        Some(Ok(VaultWatchEvent { event: Some(vault_watch_event::Event::SnapshotDone(0)), .. })) => {}
        other => panic!("want snapshot_done 0, got {:?}", other),
    }
}

async fn want_delta(s: &mut Frames, revision: i64) {
    match next(s, "delta").await {
        Some(Ok(VaultWatchEvent { event: Some(vault_watch_event::Event::Delta(c)), .. })) if c.revision == revision => {}
        other => panic!("want delta at revision {}, got {:?}", revision, other),
    }
}

/// The watch ends OUT_OF_RANGE with the relist message, and nothing follows.
async fn want_relist(s: &mut Frames, what: &str) {
    let want = collection::relist();
    match next(s, what).await {
        Some(Err(st)) if st.code() == Code::OutOfRange && st.message() == want.message() => {}
        Some(Ok(e)) => panic!("{}: a change that is not deliverable reached the watcher: {:?}", what, e),
        other => panic!("{}: want the relist signal {:?}, got {:?}", what, want, other),
    }
    if let Some(after) = next(s, what).await {
        panic!("{}: a frame followed the relist signal: {:?}", what, after);
    }
}

#[tokio::test]
async fn no_check_delivers_every_change() {
    let p = server("t1303-rust-nocheck", false).await;
    let mut a = p.watch_from(0).await;
    want_snapshot_done(&mut a).await;
    p.publish(1);
    want_delta(&mut a, 1).await;
    p.publish(2);
    want_delta(&mut a, 2).await;
}

#[tokio::test]
async fn buffered_change_is_not_replayed() {
    let p = server("t1303-rust-replay", true).await;
    let mut a = p.watch_from(0).await;
    want_snapshot_done(&mut a).await;
    p.publish(1);
    want_delta(&mut a, 1).await;
    p.publish(2);
    want_delta(&mut a, 2).await;
    // Revision 2 is in the ring, held there by watcher a. It stops being
    // deliverable: a watcher resuming after revision 1 must relist, never see it.
    p.expire(2);
    let mut b = p.watch_from(1).await;
    want_relist(&mut b, "resume after revision 1").await;
    // A watcher that already had revision 2 is not affected.
    p.publish(3);
    want_delta(&mut a, 3).await;
}

#[tokio::test]
async fn queued_change_is_checked_when_pulled() {
    let p = server("t1303-rust-queued", true).await;
    let mut a = p.watch_from(0).await;
    want_snapshot_done(&mut a).await;
    p.publish(1);
    want_delta(&mut a, 1).await;
    // Revision 2, deliverable when it leaves the ring, is queued for the
    // transport, which does not pull it yet. It stops being deliverable meanwhile.
    p.publish(2);
    tokio::time::sleep(Duration::from_millis(300)).await;
    p.expire(2);
    want_relist(&mut a, "revision 2 pulled after it expired").await;
}
