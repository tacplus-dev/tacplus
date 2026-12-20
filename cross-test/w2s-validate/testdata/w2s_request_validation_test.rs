// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Runtime coverage for W2S REQUEST (ingress) validation in the generated Rust
// REST dispatch module. A real tonic backend serves the generated
// CatalogService; the generated `rest_dispatch::dispatch` / `dispatch_stream`
// are driven directly (no hand-rolled dispatch logic) with both an invalid and
// a valid body. The invalid body must be rejected BEFORE the backend is
// reached; the valid body must reach it. The backend hit counters are what
// make the rejection meaningful: without them a dispatcher that rejected
// everything would look identical to a correct one.

use std::net::SocketAddr;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::Duration;

use tonic::transport::{Channel, Endpoint, Server};

use crate::s2sm::rest_dispatch::{self, RestDispatcher};
use crate::types::services::catalog::catalog_service_server::{
    CatalogService, CatalogServiceServer,
};
use crate::types::services::catalog::{GetItemRequest, GetItemResponse};
use crate::types::sys::mcp::mcp::{McpRequest, McpResponse};

const UNARY_PATH: &str = "/catalog.CatalogService/GetItem";
const STREAM_PATH: &str = "/catalog.CatalogService/WatchItems";
const INVALID_BODY: &[u8] = br#"{"owner":"not-an-email"}"#;
const VALID_BODY: &[u8] = br#"{"owner":"owner@example.com"}"#;

#[derive(Clone, Default)]
struct RecordingBackend {
    unary_hits: Arc<AtomicUsize>,
    stream_hits: Arc<AtomicUsize>,
}

#[tonic::async_trait]
impl CatalogService for RecordingBackend {
    async fn get_item(
        &self,
        request: tonic::Request<GetItemRequest>,
    ) -> Result<tonic::Response<GetItemResponse>, tonic::Status> {
        self.unary_hits.fetch_add(1, Ordering::SeqCst);
        let owner = request.into_inner().owner;
        Ok(tonic::Response::new(GetItemResponse {
            owner,
            ..Default::default()
        }))
    }

    type WatchItemsStream =
        futures::stream::Iter<std::vec::IntoIter<Result<GetItemResponse, tonic::Status>>>;

    async fn watch_items(
        &self,
        request: tonic::Request<GetItemRequest>,
    ) -> Result<tonic::Response<Self::WatchItemsStream>, tonic::Status> {
        self.stream_hits.fetch_add(1, Ordering::SeqCst);
        let owner = request.into_inner().owner;
        let items = vec![Ok(GetItemResponse {
            owner,
            ..Default::default()
        })];
        Ok(tonic::Response::new(futures::stream::iter(items)))
    }

    // Generated for every c2s service with an MCP-exposed rpc; the fixture
    // never opens an MCP session.
    type BrokerCatalogServiceMcpSessionStream =
        futures::stream::Empty<Result<McpResponse, tonic::Status>>;

    async fn broker_catalog_service_mcp_session(
        &self,
        _request: tonic::Request<tonic::Streaming<McpRequest>>,
    ) -> Result<tonic::Response<Self::BrokerCatalogServiceMcpSessionStream>, tonic::Status> {
        Err(tonic::Status::unimplemented("no MCP session in this fixture"))
    }
}

struct FixtureDispatcher {
    channel: Channel,
}

#[tonic::async_trait]
impl RestDispatcher for FixtureDispatcher {
    async fn channel(&self, _service_id: &str, _tenant: &str) -> Result<Channel, tonic::Status> {
        Ok(self.channel.clone())
    }

    async fn auth_header(&self, _service_id: &str) -> Option<String> {
        None
    }
}

/// Start the real generated CatalogService server on a loopback port and return
/// a dispatcher wired to it plus the backend's hit counters.
async fn start_backend() -> (FixtureDispatcher, RecordingBackend) {
    // The server keeps the listener bound here: releasing the port and binding
    // it again would race the tests running in parallel for it (#531).
    let incoming = tonic::transport::server::TcpIncoming::bind("127.0.0.1:0".parse().unwrap())
        .expect("bind loopback port");
    let addr: SocketAddr = incoming.local_addr().expect("resolve loopback port");

    let backend = RecordingBackend::default();
    let serving = backend.clone();
    tokio::spawn(async move {
        Server::builder()
            .add_service(CatalogServiceServer::new(serving))
            .serve_with_incoming(incoming)
            .await
            .expect("serve generated CatalogService");
    });

    let endpoint = Endpoint::from_shared(format!("http://{}", addr)).expect("build endpoint");
    let mut channel = None;
    for _ in 0..100 {
        match endpoint.connect().await {
            Ok(ch) => {
                channel = Some(ch);
                break;
            }
            Err(_) => tokio::time::sleep(Duration::from_millis(50)).await,
        }
    }
    let channel = channel.expect("backend never accepted a connection");
    (FixtureDispatcher { channel }, backend)
}

async fn body_text(response: axum::response::Response) -> String {
    let bytes = axum::body::to_bytes(response.into_body(), usize::MAX)
        .await
        .expect("read response body");
    String::from_utf8(bytes.to_vec()).expect("response body is utf-8")
}

#[tokio::test]
async fn rust_w2s_unary_dispatch_validates_request_before_forwarding() {
    let (dispatcher, backend) = start_backend().await;

    let rejected = rest_dispatch::dispatch(&dispatcher, UNARY_PATH, INVALID_BODY, "req-invalid")
        .await
        .expect_err("invalid request body must be rejected, not forwarded");
    assert_eq!(
        rejected.0,
        axum::http::StatusCode::BAD_REQUEST,
        "invalid request rejected with wrong status: {:?}",
        rejected
    );
    assert!(
        rejected.1.contains("request validation failed"),
        "invalid request rejected for the wrong reason: {}",
        rejected.1
    );
    assert_eq!(
        backend.unary_hits.load(Ordering::SeqCst),
        0,
        "invalid request reached the backend service"
    );

    // Positive control: the same seam must still forward a valid request.
    let ok = rest_dispatch::dispatch(&dispatcher, UNARY_PATH, VALID_BODY, "req-valid")
        .await
        .expect("valid request must be forwarded");
    assert!(
        ok.contains("owner@example.com"),
        "valid response did not carry the request owner: {}",
        ok
    );
    assert_eq!(
        backend.unary_hits.load(Ordering::SeqCst),
        1,
        "valid request did not reach the backend service"
    );
}

#[tokio::test]
async fn rust_w2s_stream_dispatch_validates_request_before_forwarding() {
    let (dispatcher, backend) = start_backend().await;

    let rejected =
        rest_dispatch::dispatch_stream(&dispatcher, STREAM_PATH, INVALID_BODY, "sse-invalid").await;
    assert_eq!(
        rejected.status(),
        axum::http::StatusCode::BAD_REQUEST,
        "invalid SSE request was not rejected"
    );
    let rejected_body = body_text(rejected).await;
    assert!(
        rejected_body.contains("request validation failed"),
        "invalid SSE request rejected for the wrong reason: {}",
        rejected_body
    );
    assert_eq!(
        backend.stream_hits.load(Ordering::SeqCst),
        0,
        "invalid SSE request reached the backend service"
    );

    // Positive control: the same seam must still open a valid stream.
    let ok = rest_dispatch::dispatch_stream(&dispatcher, STREAM_PATH, VALID_BODY, "sse-valid").await;
    assert_eq!(
        ok.status(),
        axum::http::StatusCode::OK,
        "valid SSE request was not accepted"
    );
    let ok_body = body_text(ok).await;
    assert!(
        ok_body.contains("owner@example.com"),
        "valid SSE stream did not carry the request owner: {}",
        ok_body
    );
    assert_eq!(
        backend.stream_hits.load(Ordering::SeqCst),
        1,
        "valid SSE request did not reach the backend service"
    );
}

// The vectors the Go and Java twins run too (rest_strict_decode_vectors.json,
// which run.sh copies beside this file): key spellings, and scalar containers
// and scalars given the wrong JSON shape. A language the case's refused does
// not name accepts the body.
#[tokio::test]
async fn rust_w2s_strict_decode_vectors() {
    let file: serde_json::Value = serde_json::from_str(include_str!("rest_strict_decode_vectors.json")).expect("vectors");
    let cases = file["cases"].as_array().expect("cases");
    assert!(!cases.is_empty(), "no vectors");
    let (dispatcher, backend) = start_backend().await;
    // Every case runs, and every failure is reported, as in the Go and Java twins.
    let mut failures = Vec::new();
    for c in cases {
        let name = c["name"].as_str().expect("name");
        let body = c["body"].as_str().expect("body");
        let before = backend.unary_hits.load(Ordering::SeqCst);
        let got = rest_dispatch::dispatch(&dispatcher, UNARY_PATH, body.as_bytes(), "req").await;
        let hits = backend.unary_hits.load(Ordering::SeqCst);
        match (c["refused"].get("rust").and_then(|v| v.as_str()), got) {
            (None, Err(e)) => failures.push(format!("{}: want the body accepted, got {:?}", name, e)),
            (None, Ok(_)) if hits != before + 1 => failures.push(format!("{}: the accepted body did not reach the backend", name)),
            (None, Ok(_)) => {}
            (Some(want), Ok(_)) => failures.push(format!("{}: want a 400 containing {:?}, the body was accepted", name, want)),
            (Some(want), Err(rejected)) => {
                if rejected.0 != axum::http::StatusCode::BAD_REQUEST || !rejected.1.contains(want) {
                    failures.push(format!("{}: want a 400 containing {:?}, got {:?}", name, want, rejected));
                } else if hits != before {
                    failures.push(format!("{}: a refused body reached the backend", name));
                }
            }
        }
    }
    assert!(failures.is_empty(), "strict decode vectors failed:\n{}", failures.join("\n"));
}

// The strict REST request decode (tacplus#1275): a key the request message
// does not declare, at any depth, is a 400 naming it, and the backend is
// never reached. The lenient decode config files use still skips it.
#[tokio::test]
async fn rust_w2s_strict_decode_refuses_an_unknown_key() {
    let (dispatcher, backend) = start_backend().await;
    for (body, key) in [
        (&br#"{"owner":"owner@example.com","ownr":"x"}"#[..], "ownr"),
        (&br#"{"owner":"owner@example.com","filter":{"tag":"a","tags":"b"}}"#[..], "tags"),
        (&br#"{"owner":"owner@example.com","any_of":[{"tag":"a"},{"tga":"b"}]}"#[..], "tga"),
        // A message field given a non-object value (serde names the type, not the key).
        (&br#"{"owner":"owner@example.com","filter":"x"}"#[..], "invalid type"),
        // A repeated message field given an object.
        (&br#"{"owner":"owner@example.com","any_of":{"tga":"b"}}"#[..], "invalid type"),
    ] {
        let rejected = rest_dispatch::dispatch(&dispatcher, UNARY_PATH, body, "req-unknown")
            .await
            .expect_err("a body with an unknown key must be refused");
        assert_eq!(rejected.0, axum::http::StatusCode::BAD_REQUEST, "wrong status: {:?}", rejected);
        assert!(rejected.1.contains(key), "the refusal must name {}: {}", key, rejected.1);
    }
    assert_eq!(backend.unary_hits.load(Ordering::SeqCst), 0, "a body with an unknown key reached the backend");

    let declared = br#"{"owner":"owner@example.com","filter":{"tag":"a"},"anyOf":[{"tag":"b"}]}"#;
    rest_dispatch::dispatch(&dispatcher, UNARY_PATH, declared, "req-declared")
        .await
        .expect("a body naming only declared keys must be forwarded");
    assert_eq!(backend.unary_hits.load(Ordering::SeqCst), 1, "the valid request did not reach the backend");

    let lenient = crate::types::services::catalog::get_item_request_from_json(br#"{"owner":"owner@example.com","ownr":"x"}"#)
        .expect("the lenient decode must still skip an unknown key");
    assert_eq!(lenient.owner, "owner@example.com");
    assert!(
        crate::types::services::catalog::get_item_request_from_json_strict(br#"{"owner":"owner@example.com","ownr":"x"}"#).is_err(),
        "the strict decode must refuse it"
    );
    assert!(!crate::types::strict_json::is_strict(), "the strict mode must end with its decode");
}
