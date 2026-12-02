// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// The Swift W2S leg of cross-test/rotation-clients (tacplus#323): the
// generated Swift W2SClient's server stream (SSE) through the stand-in of the
// gateway's W2S rotation wire (w2s_gateway_test.go, tacplus-dev/gateway#67) in
// front of the generated Go server, run by the Go fixture's
// TestRotationClients. Swift's W2S client carries no client-streaming or bidi
// method (those are WebSocket), so its legs are the server stream's. The
// callers below are plain caller code: nothing in them mentions rotation. The
// stream must outlive several token lifetimes with no loss, duplication or
// reordering, on one handler call with one context.
//
// Env: ROTATION_W2S_URL (the stand-in in front of the server with the
// sibling), ROTATION_W2S_PLAIN_URL (in front of the plain service only),
// ROTATION_CONTROL (tokens, the handler's ends and the stand-in's legs),
// ROTATION_TOKEN_LIFETIME_MS.

import Foundation
#if canImport(FoundationNetworking)
import FoundationNetworking
#endif
import RotationclientsModel
import Synchronization

let env = ProcessInfo.processInfo.environment
let w2sURL = env["ROTATION_W2S_URL"]!
let w2sPlainURL = env["ROTATION_W2S_PLAIN_URL"]!
let control = env["ROTATION_CONTROL"]!
let lifetime = Duration.milliseconds(Int(env["ROTATION_TOKEN_LIFETIME_MS"]!)!)
// Several token lifetimes.
let streamFor = lifetime * 3

struct Failure: Error, CustomStringConvertible {
    let description: String
}

func check(_ condition: Bool, _ message: @autoclosure () -> String) throws {
    if !condition {
        throw Failure(description: message())
    }
}

func checkSequence(_ what: String, _ got: [Int64], _ n: Int64) throws {
    try check(Int64(got.count) == n, "\(what): got \(got.count) messages, want \(n) (loss or duplication)")
    for (i, seq) in got.enumerated() {
        try check(seq == Int64(i + 1), "\(what): message \(i) is seq \(seq), want \(i + 1) (reordering, loss or duplication)")
    }
}

func get(_ path: String) async throws -> String {
    let (data, response) = try await URLSession.shared.data(from: URL(string: control + path)!)
    try check((response as? HTTPURLResponse)?.statusCode == 200, "control \(path): \(response)")
    return String(decoding: data, as: UTF8.self)
}

func handlerEnd(_ method: String) async throws -> [String: Any] {
    let deadline = ContinuousClock.now + .seconds(10)
    while true {
        let ends = try JSONSerialization.jsonObject(with: Data(try await get("/ends").utf8)) as? [[String: Any]] ?? []
        if !ends.isEmpty {
            try check(ends.count == 1, "\(method): \(ends.count) handler calls, want one: \(ends)")
            try check(ends[0]["method"] as? String == method, "handler end is \(ends[0]["method"] ?? ""), want \(method)")
            return ends[0]
        }
        try check(ContinuousClock.now < deadline, "\(method): the handler did not return within 10s")
        try await Task.sleep(for: .milliseconds(50))
    }
}

/// The stand-in's legs on the sibling since the last call: (opened, rotated).
func legs() async throws -> (Int, Int) {
    let counts = try JSONSerialization.jsonObject(with: Data(try await get("/legs").utf8)) as? [String: Any] ?? [:]
    return ((counts["opened"] as? NSNumber)?.intValue ?? 0, (counts["rotated"] as? NSNumber)?.intValue ?? 0)
}

/// The caller's token provider: alice's tokens, until revoked (the mint
/// fails) or impersonating (another subject's).
final class TokenSource: Sendable {
    private let state = Mutex<(subject: String, revoked: Bool)>(("alice@example.com", false))

    func impersonate(_ subject: String) { self.state.withLock { $0.subject = subject } }
    func revoke() { self.state.withLock { $0.revoked = true } }

    func provide() async throws -> String {
        let (subject, revoked) = self.state.withLock { ($0.subject, $0.revoked) }
        if revoked {
            throw Failure(description: "identity: caller revoked")
        }
        return try await get("/token?sub=" + subject.addingPercentEncoding(withAllowedCharacters: .alphanumerics)!)
    }
}

final class Counter: Sendable {
    private let value = Mutex<Int64>(0)
    func add() -> Int64 { self.value.withLock { $0 += 1; return $0 } }
    var current: Int64 { self.value.withLock { $0 } }
}

func client(_ baseURL: String, _ src: TokenSource) -> ViewerServiceW2SClient {
    ViewerServiceW2SClient(client: W2SClient(baseURL: baseURL, tokenProvider: { try await src.provide() }))
}

func tick(_ seq: Int64, _ m: String) -> Rotationclients_Tick {
    var t = Rotationclients_Tick()
    t.seq = seq
    t.m = m
    return t
}

// A server stream across several lifetimes, ended OK by the handler.
func serverStream() async throws {
    _ = try await legs()
    let api = client(w2sURL, TokenSource())
    let want = Int64(streamFor / .milliseconds(50))
    var got: [Int64] = []
    for try await m in try await api.generateTicks(tick(want, "down")) {
        got.append(m.seq)
    }
    try checkSequence("server stream", got, want)
    let end = try await handlerEnd("GenerateTicks")
    try check(end["code"] as? String == "OK" && end["sameContext"] as? Bool == true, "server stream: handler end \(end)")
    let (_, rotated) = try await legs()
    try check(rotated >= 2, "server stream: \(rotated) rotations, want several: the stream did not rotate")
    print("server stream: \(want) ticks across \(rotated) rotations, one handler call")
}

// streamError reads a server stream of ticks forever until it ends: the error
// it ended with (nil for an OK end), how long it lasted and how many ticks
// arrived. first runs once the first tick has arrived.
func streamError(_ api: ViewerServiceW2SClient, first: @escaping @Sendable () -> Void) async throws -> (W2SClientError?, Duration, Int64) {
    let ticks = Counter()
    let opened = ContinuousClock.now
    do {
        for try await _ in try await api.generateTicks(tick(0, "down")) {
            if ticks.add() == 1 {
                first()
            }
        }
        return (nil, opened.duration(to: .now), ticks.current)
    } catch let error as W2SClientError {
        return (error, opened.duration(to: .now), ticks.current)
    }
}

// A rotation with another subject's token is refused: PERMISSION_DENIED.
func anotherSubjectRefused() async throws {
    let src = TokenSource()
    let (err, took, ticks) = try await streamError(client(w2sURL, src)) { src.impersonate("mallory@example.com") }
    try check(ticks > 0, "another subject: no tick arrived before the refusal")
    guard case .status(7, _)? = err else {
        throw Failure(description: "another subject: the stream ended with \(String(describing: err)), want 7 (PERMISSION_DENIED)")
    }
    try check(took < lifetime * 2 + .seconds(3), "another subject: the stream lasted \(took)")
    let end = try await handlerEnd("GenerateTicks")
    try check(end["cancelled"] as? Bool == true && end["subject"] as? String == "alice@example.com", "another subject: handler end \(end)")
    print("another subject: refused PERMISSION_DENIED after \(took)")
}

// A revoked caller is cut off within one lifetime: UNAUTHENTICATED.
func revokedCutOff() async throws {
    let src = TokenSource()
    let (err, took, _) = try await streamError(client(w2sURL, src)) { src.revoke() }
    guard case .status(16, _)? = err else {
        throw Failure(description: "revoked: the stream ended with \(String(describing: err)), want 16 (UNAUTHENTICATED)")
    }
    try check(took < lifetime + .seconds(3), "revoked: the stream lasted \(took), want it cut off within one lifetime")
    let end = try await handlerEnd("GenerateTicks")
    try check(end["cancelled"] as? Bool == true, "revoked: the handler's context was not cancelled: \(end)")
    print("revoked: cut off UNAUTHENTICATED after \(took)")
}

// Through a gateway in front of a server without the sibling: the plain
// method (no event: session), ended in an error at exp. The gateway's plain
// path carries the message alone, no code.
func fallsBackToPlain() async throws {
    let (err, took, ticks) = try await streamError(client(w2sPlainURL, TokenSource())) {}
    try check(ticks > 0, "fallback: no tick arrived on the plain method (\(String(describing: err)))")
    try check(err != nil, "fallback: the plain stream ended OK, want an error at its token's exp")
    try check(took < lifetime + .seconds(3), "fallback: the plain stream lasted \(took)")
    _ = try await handlerEnd("GenerateTicks")
    print("fallback: the plain method, ended at exp after \(took)")
}

let legsToRun: [(String, () async throws -> Void)] = [
    ("serverStream", serverStream),
    ("anotherSubjectRefused", anotherSubjectRefused),
    ("revokedCutOff", revokedCutOff),
    ("fallsBackToPlain", fallsBackToPlain),
]
// The leg marker and a leg's failure go to stderr, unbuffered: stdout is a
// pipe here, block-buffered, and lost when the process exits on a failure.
func report(_ line: String) {
    FileHandle.standardError.write(Data((line + "\n").utf8))
}
for (name, leg) in legsToRun {
    report("--- \(name)")
    do {
        try await leg()
    } catch {
        report("Fatal error: \(name): \(error)")
        report("LegError: \(name): \(error)")
        exit(1)
    }
}
print("swift w2s rotation legs OK")
