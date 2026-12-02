// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/parser"
)

// tacplus#323 (the gateway's wire, tacplus-dev/gateway#67): the TypeScript W2S
// client carries a server stream (SSE) across token lifetimes by opening it
// with `x-tacplus-session: new` and rotating with a new request presenting the
// session id, and a WebSocket stream by a `rotate` frame on the same socket.
// The caller's surface does not change: the same method, the same return type.
func TestTypeScriptW2SServerStreamRotates(t *testing.T) {
	m := &parser.MethodInfo{Name: "GenerateTicks", InputType: "Tick", FullInputType: "svc.Tick", OutputType: "Tick", FullOutputType: "svc.Tick", ServerStreaming: true, HttpPath: "/svc/TickerService/GenerateTicks", HttpMethod: "POST"}
	svc := &parser.ServiceInfo{Name: "TickerService", IsC2S: true, Methods: []*parser.MethodInfo{m}}
	out := generateTsGrpcOverRestStreamMethod(svc, m, &parser.ProtoInfo{Package: "svc"}, true)
	for _, want := range []string{
		"this.openSse(",
		"Promise<AsyncIterable<types.Tick>>",
		"this.transport.postStream(",
		"...leg,",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the server stream is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "return streamSse(response") {
		t.Errorf("the server stream still reads one plain response:\n%s", out)
	}

	helpers := tsW2SSseClientHelpers("svc")
	for _, want := range []string{
		// No readable exp (an opaque token, no token at all): the plain stream.
		"w2sTokenExpiry(authorization)",
		"return streamSse(await open({}), parse);",
		"new W2SRotatingSse<T>(",
	} {
		if !strings.Contains(helpers, want) {
			t.Errorf("openSse is missing %q:\n%s", want, helpers)
		}
	}

	rotation := tsW2SRotationHelpers()
	for _, want := range []string{
		"'x-tacplus-session': session",
		"'new'",
		"ev.event === 'last'",
		".event !== 'session'",
		"W2S_ROTATE_AT = 0.75",
		"W2S_ROTATE_MIN_MS = 250",
		"W2S_ROTATE_RETRY_MS = 1_000",
		"grpc-status",
		// UNAUTHENTICATED retried once with a fresh token; PERMISSION_DENIED never.
		"error.code === 16",
		"code === 7",
		"type: 'rotate'",
		"frame?.type !== 'rotated'",
		"atob(",
	} {
		if !strings.Contains(rotation, want) {
			t.Errorf("the rotation helpers are missing %q", want)
		}
	}
	// The W2S client runs in browsers: no node Buffer.
	if strings.Contains(rotation, "Buffer.") {
		t.Errorf("the rotation helpers use node's Buffer, which a browser lacks")
	}
}

// An auth-disabled server stream carries no token: openSse is told so, and
// takes the plain stream.
func TestTypeScriptW2SAuthDisabledServerStreamDoesNotRotate(t *testing.T) {
	m := &parser.MethodInfo{Name: "Watch", InputType: "Tick", FullInputType: "svc.Tick", OutputType: "Tick", FullOutputType: "svc.Tick", ServerStreaming: true, AuthDisabled: true, HttpPath: "/svc/TickerService/Watch", HttpMethod: "POST"}
	svc := &parser.ServiceInfo{Name: "TickerService", IsC2S: true, Methods: []*parser.MethodInfo{m}}
	out := generateTsGrpcOverRestStreamMethod(svc, m, &parser.ProtoInfo{Package: "svc"}, false)
	if !strings.Contains(out, "this.openSse(") || !strings.Contains(out, "false,") {
		t.Errorf("the auth-disabled stream does not open plainly:\n%s", out)
	}
}

// A WebSocket stream rotates from its start frame, and the gateway's
// `rotated` answers never reach the caller as messages.
func TestTypeScriptW2SWebSocketRotates(t *testing.T) {
	helpers := tsW2SClientHelpers("svc", true)
	for _, want := range []string{
		"new W2SWsRotation(",
		"this.wsRotations.get(ws)?.stop()",
		"envelope?.type === 'rotated'",
	} {
		if !strings.Contains(helpers, want) {
			t.Errorf("the WebSocket helpers are missing %q", want)
		}
	}
	if !strings.Contains(tsW2SRotationHelpers(), "class W2SWsRotation") {
		t.Errorf("no W2SWsRotation in the rotation helpers")
	}
}

// The fetch transport sends the headers a rotating stream asks for.
func TestTypeScriptW2SFetchTransportSendsStreamHeaders(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "templates", "typescript", "types", "w2sm.ts.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := string(raw)
	for _, fn := range []string{"async getStream(", "async postStream("} {
		i := strings.Index(tmpl, fn)
		if i < 0 {
			t.Fatalf("no %s in w2sm.ts.tmpl", fn)
		}
		body := tmpl[i:]
		body = body[:strings.Index(body, "\n  }\n")]
		if !strings.Contains(body, "...opts?.headers") {
			t.Errorf("%s does not merge opts.headers:\n%s", fn, body)
		}
	}
}
