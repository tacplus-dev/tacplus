// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"
)

// The Swift W2S client builds on Linux (tacplus#323): swift-corelibs-foundation
// has no URLSession.bytes(for:), so the SSE transport is a data delegate on a
// per-call session, the same on every platform.
func TestSwiftW2SStreamTransportIsPortable(t *testing.T) {
	tmpl, err := loadSwiftTemplate("W2SClient.swift.tmpl")
	if err != nil {
		t.Fatalf("loadSwiftTemplate: %v", err)
	}
	if strings.Contains(tmpl, ".bytes(for:") {
		t.Error("the Swift W2S client must not use URLSession.bytes(for:): swift-corelibs-foundation lacks it")
	}
	for _, want := range []string{
		"URLSessionDataDelegate",
		"didReceive response: URLResponse",
		"didReceive data: Data",
		"didCompleteWithError",
		"finishTasksAndInvalidate()",
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("Swift W2S template missing portable SSE transport marker %q", want)
		}
	}
}

// A W2S server stream rotates on the gateway's wire (tacplus#323,
// tacplus-dev/gateway#67): it opts in with x-tacplus-session: new, reads the
// session id from the first event, rotates at 75% of its token's lifetime with
// a new request carrying the id, reads the old leg to its `last`, and fails
// closed on a refusal.
func TestSwiftW2SSSERotation(t *testing.T) {
	tmpl, err := loadSwiftTemplate("W2SClient.swift.tmpl")
	if err != nil {
		t.Fatalf("loadSwiftTemplate: %v", err)
	}
	for _, want := range []string{
		`"x-tacplus-session"`,
		`"new"`,
		`case "session"`,
		`case "last"`,
		"static let rotateAt = 0.75",
		"static func tokenExpiry(",
		"case status(code: Int, message: String)",
		`"grpc-status"`,
		"W2SRotatingStream",
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("Swift W2S template missing SSE rotation marker %q", want)
		}
	}
	// The parser carries an event's name, so session/last/error are told
	// apart from data.
	if !strings.Contains(tmpl, "let name: String") {
		t.Error("W2SSSEEvent must carry its event name")
	}
}

// The method a caller writes against is unchanged: rotation is inside
// invokeStream.
func TestSwiftW2SRotationKeepsTheSignature(t *testing.T) {
	rendered := renderW2SFixture(t)
	want := "public func listEvents(_ request: Contractclient_ContractRequest) async throws -> AsyncThrowingStream<Contractclient_ContractEvent, Error>"
	if !strings.Contains(rendered, want) {
		t.Errorf("rendered Swift W2S client lost the server-streaming signature %q", want)
	}
	if strings.Contains(rendered, "func listEvents(_ request: Contractclient_ContractRequest, ") {
		t.Error("rotation must not add a parameter to the generated method")
	}
}
