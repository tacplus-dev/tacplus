// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

//! The generated Rust member port's in-process forms (tacplus#1222):
//! `listen_handler` hands each admitted byte session to the application and
//! `open` opens one, both as a [`memberport::ByteSession`] with no loopback
//! connection, over the same wire, admission, receiver checks, rotation,
//! expiry and faults as `listen` and `forward`. The twin of
//! MemberPortInProcessTest.java; cross-test/memberport/run.sh copies it into
//! the generated memberport crate.

mod support;

use std::io::ErrorKind;
use std::net::SocketAddr;
use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering};
use std::sync::{Arc, RwLock};
use std::time::{Duration, Instant};

use memberport::{ByteSession, MemberPort};
use support::peer::{self, PeerResult, Server};
use support::*;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::sync::mpsc;
use tonic::Code;

/// A member port serving in process: the sessions its handler was handed,
/// and how many there were.
struct Served {
    addr: SocketAddr,
    sessions: mpsc::UnboundedReceiver<ByteSession>,
    handled: Arc<AtomicUsize>,
}

impl Served {
    async fn next(&mut self) -> ByteSession {
        tokio::time::timeout(Duration::from_secs(10), self.sessions.recv())
            .await
            .expect("the handler was handed a session within 10s")
            .expect("the handler is live")
    }
}

async fn serve(port: &MemberPort) -> Served {
    let (tx, sessions) = mpsc::unbounded_channel();
    let handled = Arc::new(AtomicUsize::new(0));
    let count = handled.clone();
    let addr = port
        .listen_handler(loopback0(), move |s: ByteSession| {
            count.fetch_add(1, Ordering::SeqCst);
            let _ = tx.send(s);
        })
        .await
        .expect("listen_handler");
    Served { addr, sessions, handled }
}

/// Sends `n` bytes of `send_seed`'s stream in `chunk`-byte writes (pausing
/// after each), then shuts down, while it reads and checks `expect_seed`'s
/// stream to EOF: one in-process session, both ways at once.
async fn exchange(s: ByteSession, send_seed: u64, n: u64, expect_seed: u64, chunk: usize, pause: Duration) -> PeerResult {
    let (mut r, mut w) = tokio::io::split(s);
    let writer = tokio::spawn(async move {
        let mut stream = peer::Stream::new(send_seed);
        let mut buf = vec![0u8; chunk];
        let mut sent = 0u64;
        while sent < n {
            let len = ((n - sent) as usize).min(chunk);
            stream.fill(&mut buf[..len]);
            w.write_all(&buf[..len]).await?;
            sent += len as u64;
            if !pause.is_zero() {
                tokio::time::sleep(pause).await;
            }
        }
        w.shutdown().await?;
        Ok::<_, std::io::Error>(w)
    });
    let mut stream = peer::Stream::new(expect_seed);
    let mut buf = vec![0u8; 16 * 1024];
    let mut received = 0u64;
    let mut result = PeerResult::default();
    loop {
        match r.read(&mut buf).await {
            Ok(0) => break,
            Ok(k) => {
                if let Some(bad) = stream.check(&buf[..k]) {
                    result.first_mismatch = Some(received + bad as u64);
                    received += k as u64;
                    break;
                }
                received += k as u64;
            }
            Err(e) => {
                result.error = Some(e.to_string());
                result.error_kind = Some(e.kind());
                break;
            }
        }
    }
    result.received = received;
    // Both halves are held until both directions are done: dropping the
    // session early would drop it.
    match writer.await.expect("writer task") {
        Ok(w) => drop(r.unsplit(w)),
        Err(e) if result.error.is_none() => {
            result.error = Some(format!("send failed: {}", e));
            result.error_kind = Some(e.kind());
        }
        Err(_) => {}
    }
    result
}

/// Reads until the session fails or ends; the error, and when it came.
async fn read_until_error(s: &mut ByteSession, within: Duration) -> (std::io::Result<usize>, Instant) {
    let mut buf = vec![0u8; 16 * 1024];
    let deadline = Instant::now() + within;
    loop {
        let left = deadline.saturating_duration_since(Instant::now());
        match tokio::time::timeout(left, s.read(&mut buf)).await {
            Err(_) => panic!("the session neither failed nor ended within {:?}", within),
            Ok(Ok(n)) if n > 0 => continue,
            Ok(r) => return (r, Instant::now()),
        }
    }
}

fn assert_reset(r: std::io::Result<usize>, what: &str) {
    match r {
        Err(e) => assert_eq!(e.kind(), ErrorKind::ConnectionReset, "{}: ECONNRESET, not another error: {}", what, e),
        Ok(n) => panic!("{}: a dropped session is a reset, not an EOF: read {}", what, n),
    }
}

// ==== Correctness ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn bytes_cross_both_ways_in_process_across_several_token_rotations() {
    let fleet = Fleet::new();
    // 3-second tokens renewed with 2 seconds left, as in the loopback
    // rotation case: the client rotates about every 2.25 seconds.
    let am = Minter::new(&fleet, X, 3, 2);
    let bm = Minter::new(&fleet, X, 3, 2);
    let a = member_with(&fleet, am.source(), &Arc::new(RwLock::new(fleet.leaf(X, SVC, true))), fleet.jwk_lookup());
    let b = member_with(&fleet, bm.source(), &Arc::new(RwLock::new(fleet.leaf(X, SVC, true))), fleet.jwk_lookup());
    let mut served = serve(&b).await;
    let start = Instant::now();
    let opened = a.open(served.addr).await.expect("open");
    let server_side = served.next().await;
    // Both directions trickle at once for about 8 seconds, so every cutover
    // has bytes in flight each way.
    let pause = Duration::from_millis(20);
    let server = tokio::spawn(exchange(server_side, 21, 800_000, 22, 2048, pause));
    let r = exchange(opened, 22, 800_000, 21, 2048, pause).await;
    let elapsed = start.elapsed();
    assert!(r.ok(800_000), "opened side: no loss, duplication or reordering: {:?}", r);
    let sr = server.await.unwrap();
    assert!(sr.ok(800_000), "served side: {:?}", sr);
    assert!(elapsed > Duration::from_millis(6_500), "the session must outlive two token lifetimes, took {:?}", elapsed);
    assert_eq!(served.handled.load(Ordering::SeqCst), 1, "one byte session: the handler was called once");
    assert!(am.mints.load(Ordering::SeqCst) >= 3, "the client rotated onto new tokens: {} mints", am.mints.load(Ordering::SeqCst));
}

// ==== Refusals: the handler is never called ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn peers_without_a_valid_member_token_never_reach_the_handler() {
    let fleet = Fleet::new();
    let served = serve(&member(&fleet, X)).await;
    let ch = raw_channel(served.addr);
    let other_tenant = fleet.mint(SVC, Y, &aud(), 300);
    for (code, what, token) in [
        (Code::Unauthenticated, "no token", None),
        (Code::Unauthenticated, "garbage token", Some("not-a-token")),
        (Code::PermissionDenied, "tenant Y's token", Some(other_tenant.as_str())),
    ] {
        let r = Raw::open(&ch, token);
        r.send(open_chunk()).await.send(data(&[1, 2, 3])).await;
        assert_refused(code, &r.status(Duration::from_secs(5)).await, what);
    }
    // A member of tenant Y, through its own port's open, is refused too.
    assert!(member(&fleet, Y).open(served.addr).await.is_err(), "tenant Y's member cannot open a session to tenant X's");
    tokio::time::sleep(Duration::from_millis(200)).await;
    assert_eq!(served.handled.load(Ordering::SeqCst), 0, "no refused stream reaches the handler");
}

// ==== Expiry ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn an_unrotated_session_fails_its_in_process_read_with_a_reset_at_exp() {
    let fleet = Fleet::new();
    let stuck = Minter::new(&fleet, X, 3, 1);
    let a = member_with(&fleet, stuck.source(), &Arc::new(RwLock::new(fleet.leaf(X, SVC, true))), fleet.jwk_lookup());
    let mut served = serve(&member(&fleet, X)).await;
    let token = stuck.token().await;
    stuck.never_renew.store(true, Ordering::SeqCst);
    let exp_millis = token::Token::parse(&token).unwrap().expiration().unwrap() * 1000;
    let mut opened = a.open(served.addr).await.expect("open");
    let mut server_side = served.next().await;
    opened.write_all(&[1, 2, 3]).await.unwrap();
    let mut got = [0u8; 3];
    server_side.read_exact(&mut got).await.unwrap();
    assert_eq!(got, [1, 2, 3], "the session works until exp");
    let (r, _) = read_until_error(&mut opened, Duration::from_secs(8)).await;
    let late = now_millis() - exp_millis;
    assert_reset(r, "the opened side at exp");
    assert!(late > -250 && late < 1_500, "dropped at exp, not before or long after: {}ms after it", late);
    let (r, _) = read_until_error(&mut server_side, Duration::from_secs(5)).await;
    assert_reset(r, "the served side at exp");
}

// ==== Backpressure ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn a_slow_reader_stalls_the_writer_and_drops_nothing() {
    let fleet = Fleet::new();
    let a = member(&fleet, X);
    let mut served = serve(&member(&fleet, X)).await;
    let mut opened = a.open(served.addr).await.expect("open");
    let mut server_side = served.next().await; // not read yet: a stalled reader
    let total = 64 * MB;
    let written = Arc::new(AtomicU64::new(0));
    let w = written.clone();
    let writer = tokio::spawn(async move {
        let mut stream = peer::Stream::new(32);
        let mut buf = vec![0u8; 64 * 1024];
        while w.load(Ordering::SeqCst) < total {
            let len = (buf.len() as u64).min(total - w.load(Ordering::SeqCst)) as usize;
            stream.fill(&mut buf[..len]);
            opened.write_all(&buf[..len]).await.expect("write");
            w.fetch_add(len as u64, Ordering::SeqCst);
        }
        opened.shutdown().await.expect("shutdown");
        opened
    });
    tokio::time::sleep(Duration::from_secs(3)).await;
    let buffered = written.load(Ordering::SeqCst);
    assert!(
        buffered < 24 * MB,
        "a stalled reader must stall the writer, not buffer: {} bytes written of {}",
        buffered,
        total
    );
    assert!(!writer.is_finished(), "the writer waits");
    // The reader resumes: every byte must still arrive, in order.
    let mut stream = peer::Stream::new(32);
    let mut buf = vec![0u8; 64 * 1024];
    let mut received = 0u64;
    loop {
        let n = tokio::time::timeout(Duration::from_secs(60), server_side.read(&mut buf))
            .await
            .expect("bytes keep moving")
            .expect("read");
        if n == 0 {
            break;
        }
        assert_eq!(stream.check(&buf[..n]), None, "intact at offset {}", received);
        received += n as u64;
    }
    assert_eq!(received, total);
    let opened = writer.await.unwrap();
    assert_eq!(written.load(Ordering::SeqCst), total);
    drop((opened, server_side));
}

// ==== One wire: in process and loopback interoperate ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn an_in_process_server_takes_a_loopback_client_and_a_loopback_server_an_in_process_client() {
    let fleet = Fleet::new();
    // In-process server (an echo handler), loopback client (forward).
    let b = member(&fleet, X);
    let b_addr = b
        .listen_handler(loopback0(), |s: ByteSession| {
            tokio::spawn(async move {
                let (mut r, mut w) = tokio::io::split(s);
                let _ = tokio::io::copy(&mut r, &mut w).await;
                let _ = w.shutdown().await;
                // Held until the copy is done; dropped after both fins.
                drop(r.unsplit(w));
            });
        })
        .await
        .expect("listen_handler");
    let fwd = member(&fleet, X).forward(b_addr).await.expect("forward");
    let r = blocking(move || peer::exchange(fwd, 201, 2 * MB, 201)).await;
    assert!(r.ok(2 * MB), "loopback client to an in-process server: {:?}", r);
    // Loopback server (listen to a pushing peer), in-process client (open).
    let server = Server::push(202, 2 * MB, 203);
    let c_addr = member(&fleet, X).listen(loopback0(), server.addr).await.expect("listen");
    let opened = member(&fleet, X).open(c_addr).await.expect("open");
    let r = exchange(opened, 203, MB, 202, 16 * 1024, Duration::ZERO).await;
    assert!(r.ok(2 * MB), "in-process client to a loopback server: {:?}", r);
    wait_for("server result", Duration::from_secs(10), || server.result_count() == 1).await;
    let sr = server.result(1).unwrap();
    assert!(sr.ok(MB), "the loopback server's side: {:?}", sr);
}

// ==== Half close ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn shutdown_sends_fin_and_the_other_direction_still_flows() {
    let fleet = Fleet::new();
    let a = member(&fleet, X);
    let mut served = serve(&member(&fleet, X)).await;
    // The opened side shuts down at once; the served side still sends 1 MiB after.
    let opened = a.open(served.addr).await.expect("open");
    let server_side = served.next().await;
    let server = tokio::spawn(exchange(server_side, 5, MB, 6, 16 * 1024, Duration::ZERO));
    let r = exchange(opened, 6, 0, 5, 16 * 1024, Duration::ZERO).await;
    assert!(r.ok(MB), "opened side shut down first: {:?}", r);
    let sr = server.await.unwrap();
    assert!(sr.ok(0), "the served side read the fin as EOF: {:?}", sr);
    // The served side shuts down at once; the opened side still sends 1 MiB after.
    let opened = a.open(served.addr).await.expect("open");
    let server_side = served.next().await;
    let server = tokio::spawn(exchange(server_side, 7, 0, 8, 16 * 1024, Duration::ZERO));
    let r = exchange(opened, 8, MB, 7, 16 * 1024, Duration::ZERO).await;
    assert!(r.ok(0), "the opened side read the fin as EOF: {:?}", r);
    let sr = server.await.unwrap();
    assert!(sr.ok(MB), "served side shut down first: {:?}", sr);
}

// ==== Faults ====

#[tokio::test(flavor = "multi_thread", worker_threads = 4)]
async fn dropping_or_closing_a_side_or_the_port_resets_the_other() {
    let fleet = Fleet::new();
    let a = member(&fleet, X);
    let b = member(&fleet, X);
    let mut served = serve(&b).await;

    // The opened side is dropped: the served side's read fails with a reset.
    let mut opened = a.open(served.addr).await.expect("open");
    let mut server_side = served.next().await;
    opened.write_all(b"hello").await.unwrap();
    let mut got = [0u8; 5];
    server_side.read_exact(&mut got).await.unwrap();
    drop(opened);
    let (r, _) = read_until_error(&mut server_side, Duration::from_secs(5)).await;
    assert_reset(r, "the served side, after the opened side was dropped");

    // The served side is closed: the opened side's read fails with a reset.
    let mut opened = a.open(served.addr).await.expect("open");
    let server_side = served.next().await;
    server_side.close();
    let (r, _) = read_until_error(&mut opened, Duration::from_secs(5)).await;
    assert_reset(r, "the opened side, after the served side was closed");
    assert_reset(opened.write_all(b"more").await.map(|_| 0), "a write after the reset");

    // The opening port is closed: both sides fail with a reset.
    let mut opened = a.open(served.addr).await.expect("open");
    let mut server_side = served.next().await;
    a.close();
    let (r, _) = read_until_error(&mut opened, Duration::from_secs(5)).await;
    assert_reset(r, "the opened side, after its port closed");
    let (r, _) = read_until_error(&mut server_side, Duration::from_secs(5)).await;
    assert_reset(r, "the served side, after the opening port closed");
    assert!(a.open(served.addr).await.is_err(), "a closed port opens nothing more");

    // The serving port is closed: the opened side fails with a reset.
    let c = member(&fleet, X);
    let mut opened = c.open(served.addr).await.expect("open");
    let _server_side = served.next().await;
    b.close();
    let (r, _) = read_until_error(&mut opened, Duration::from_secs(5)).await;
    assert_reset(r, "the opened side, after the serving port closed");

    // A member of another tenant: open fails, in either direction.
    let y = member(&fleet, Y);
    let y_served = serve(&y).await;
    assert!(member(&fleet, X).open(y_served.addr).await.is_err(), "tenant X cannot open to tenant Y's member");
    let x_served = serve(&member(&fleet, X)).await;
    assert!(y.open(x_served.addr).await.is_err(), "tenant Y cannot open to tenant X's member");
    tokio::time::sleep(Duration::from_millis(200)).await;
    assert_eq!(y_served.handled.load(Ordering::SeqCst), 0);
    assert_eq!(x_served.handled.load(Ordering::SeqCst), 0);
}
