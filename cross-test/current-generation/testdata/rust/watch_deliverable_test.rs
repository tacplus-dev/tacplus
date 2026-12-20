// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the WATCH runtime's per-delivery check (tacplus#1303). NOT
// generated: run.sh copies this file into the record-egress fixture's generated
// crate's tests/ directory, where the root package's `cargo test --tests` runs
// it. Twin of watch_deliverable_test.go and WatchDeliverableTest.java: the same
// six cases in each language that generates the WATCH runtime.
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
//
// And for snapshot items (tacplus#1321), behind an item_deliverable check that
// models a soft-delete deadline on a clock the test sets:
//   - no item check: every snapshot item is delivered, an expired row included;
//   - a row whose deadline passes after the snapshot was read, while its frame
//     waits queued and not yet pulled by the transport, is not delivered: the
//     watcher gets the relist signal, with no later item and no snapshot_done;
//   - a clock that cannot tell withholds a row that has a deadline (fail closed).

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
    /// Snapshot rows (#1321): "a" (no deadline), "b" (deadline 100) and "c" (no
    /// deadline) when set.
    rows: bool,
    /// Set once the wrapper asks the snapshot for more after row c: every row's
    /// frame is queued by then.
    drained: Arc<std::sync::atomic::AtomicBool>,
    item_check: bool,
    /// The clock the item check reads: (now, whether it can tell).
    clock: Arc<Mutex<(i64, bool)>>,
}

fn row(id: &str) -> VaultRow {
    VaultRow { row_id: id.to_string(), namespace: NAMESPACE.to_string(), owner: SUBJECT.to_string(), ..Default::default() }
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
        // False once the row's deadline has passed, or when the clock cannot
        // tell; a row with no deadline asks no clock.
        let item_deliverable: Option<collection::Deliverable<VaultRow>> = if self.item_check {
            let clock = self.clock.clone();
            Some(Arc::new(move |r: &VaultRow| {
                if r.row_id != "b" {
                    return true;
                }
                let (now, ok) = *clock.lock().unwrap();
                ok && now < 100
            }))
        } else {
            None
        };
        let snapshot: collection::WatchStream<VaultRow> = if self.rows {
            let drained = self.drained.clone();
            let rows = tokio_stream::iter(vec![Ok(row("a")), Ok(row("b")), Ok(row("c"))]);
            Box::pin(rows.chain(tokio_stream::iter(std::iter::from_fn(move || -> Option<Result<VaultRow, Status>> {
                drained.store(true, std::sync::atomic::Ordering::SeqCst);
                None
            }))))
        } else {
            Box::pin(tokio_stream::empty())
        };
        Ok(collection::WatchSource {
            scope: self.scope.clone(),
            snapshot,
            revision: 0,
            changes: Box::new(move || match feed {
                Some(rx) => Box::pin(tokio_stream::wrappers::UnboundedReceiverStream::new(rx)) as collection::WatchStream<VaultWatchChange>,
                None => Box::pin(tokio_stream::empty()),
            }),
            deliverable,
            item_deliverable,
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
    clock: Arc<Mutex<(i64, bool)>>,
    drained: Arc<std::sync::atomic::AtomicBool>,
}

async fn server(scope: &str, check: bool) -> Server {
    plane_server(scope, check, false, false).await
}

/// A snapshot of rows "a" and "b", with the clock at 50.
async fn item_server(scope: &str, item_check: bool) -> Server {
    plane_server(scope, false, true, item_check).await
}

async fn plane_server(scope: &str, check: bool, rows: bool, item_check: bool) -> Server {
    let (tx, rx) = mpsc::unbounded_channel();
    let expired = Arc::new(Mutex::new(HashSet::new()));
    let clock = Arc::new(Mutex::new((50, true)));
    let drained = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let plane = Plane {
        scope: scope.to_string(),
        check,
        feed: Mutex::new(Some(rx)),
        expired: expired.clone(),
        rows,
        item_check,
        clock: clock.clone(),
        drained: drained.clone(),
    };
    let wrapper = ValidationWrapper::new(Arc::new(plane));
    wrapper.set_authenticate_func(Some(Arc::new(Admit))).await;
    Server { wrapper, feed: tx, expired, clock, drained }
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
    fn set_clock(&self, now: i64, ok: bool) {
        *self.clock.lock().unwrap() = (now, ok);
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

async fn want_item(s: &mut Frames, id: &str) {
    match next(s, "snapshot_item").await {
        Some(Ok(VaultWatchEvent { event: Some(vault_watch_event::Event::SnapshotItem(r)), .. })) if r.row_id == id => {}
        other => panic!("want snapshot_item {}, got {:?}", id, other),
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

#[tokio::test]
async fn no_item_check_delivers_every_snapshot_item() {
    let p = item_server("t1321-rust-noitemcheck", false).await;
    p.set_clock(100, true); // row b is past its deadline: with no check, it still goes out
    let mut a = p.watch_from(0).await;
    want_item(&mut a, "a").await;
    want_item(&mut a, "b").await;
    want_item(&mut a, "c").await;
    want_snapshot_done(&mut a).await;
}

#[tokio::test]
async fn snapshot_item_past_deadline_when_pulled_is_withheld() {
    let p = item_server("t1321-rust-itemdeadline", true).await;
    // Every row was deliverable when the snapshot was read, and is queued for
    // the transport, which does not pull them yet. Row b's deadline passes meanwhile.
    let mut a = p.watch_from(0).await;
    let queued = tokio::time::Instant::now();
    while !p.drained.load(std::sync::atomic::Ordering::SeqCst) {
        assert!(queued.elapsed() < Duration::from_secs(10), "the snapshot was not drained within 10s");
        tokio::time::sleep(Duration::from_millis(10)).await;
    }
    p.set_clock(100, true);
    want_item(&mut a, "a").await;
    want_relist(&mut a, "row b past its deadline").await;
}

#[tokio::test]
async fn snapshot_item_withheld_when_clock_cannot_tell() {
    let p = item_server("t1321-rust-itemclock", true).await;
    p.set_clock(0, false);
    let mut a = p.watch_from(0).await;
    want_item(&mut a, "a").await; // no deadline: asks no clock
    want_relist(&mut a, "row b with a clock that cannot tell").await;
}
