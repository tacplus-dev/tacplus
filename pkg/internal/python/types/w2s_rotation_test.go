// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"strings"
	"testing"
)

// tacplus#323 on tacplus-dev/gateway#67's wire: the Python W2S client carries a
// server stream (SSE) across token lifetimes by opening it with
// `x-tacplus-session: new` and, at about 75% of the token's lifetime, a new
// request presenting the session id and a fresh token, reading the old
// response to its `event: last`. A response with no `event: session` does not
// rotate.
func TestPythonW2SServerStreamsRotate(t *testing.T) {
	tmpl := readPythonTemplate(t, "python/types/w2sclient.py.tmpl")
	for _, want := range []string{
		`"x-tacplus-session"`,
		`_W2S_SESSION_NEW = "new"`,
		`_W2S_ROTATE_AT = 0.75`,
		`def _w2s_token_expiry(`,
		`class _W2SRotatingSse:`,
		// The first event decides: `session` rotates, anything else is plain.
		`if first.event != "session":`,
		`if event.event == "last":`,
		// A refused rotation is the last: 401 once more with a fresh token, 403
		// never.
		`if leg is None and code == 16:`,
		`self._refused = code`,
		// A leg's end in an error carries its gRPC code.
		`raise ProtoError(code, message)`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("w2sclient template missing %q", want)
		}
	}
	// The server-streaming entry point takes the rotating path when the
	// token has a readable exp.
	if !strings.Contains(tmpl, "_W2SRotatingSse(self, method, path, body, response_class, validate_response, auth)") {
		t.Errorf("_stream_sse does not open a rotating stream")
	}
}

// A WebSocket stream (client-streaming, bidi) rotates in place: a `rotate`
// frame with the fresh token at about 75% of its lifetime, the gateway's
// `rotated` answer consumed by the client, never surfaced as a message.
func TestPythonW2SWebSocketStreamsRotate(t *testing.T) {
	tmpl := readPythonTemplate(t, "python/types/w2sclient.py.tmpl")
	for _, want := range []string{
		`class _W2SWsRotation:`,
		`{"type": "rotate", "authorization": authorization}`,
		`def _is_rotated_frame(`,
		// Every receive path skips the gateway's `rotated` frames.
		`if self._rotation_frame(ws, value):`,
		`rotation = self._start_ws_rotation(ws, start_auth)`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("w2sclient template missing %q", want)
		}
	}
	if n := strings.Count(tmpl, "if self._rotation_frame(ws, value):"); n < 2 {
		t.Errorf("_recv_ws_json and _recv_ws_unit must both skip rotated frames (found %d)", n)
	}
	if !strings.Contains(tmpl, "if self._client._rotation_frame(ws, value):") {
		t.Errorf("the bidi handle must skip rotated frames")
	}
}

// The client-streaming methods start the rotation after their start frame and
// stop it with the socket.
func TestPythonW2SClientStreamMethodsRotate(t *testing.T) {
	tmpl := readPythonTemplate(t, "python/types/w2sclient.py.tmpl")
	if !strings.Contains(tmpl, "async def _send_start_frame(self, ws, auth_required: bool) -> Optional[str]:") {
		t.Errorf("_send_start_frame must return the start token, which the rotation is scheduled from")
	}
	if !strings.Contains(tmpl, "self._ws_rotations") {
		t.Errorf("the client must keep each socket's rotation, so receives can route rotated frames to it")
	}
}
