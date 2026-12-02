// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

// A stand-in for the gateway's W2S rotation wire (tacplus#323,
// tacplus-dev/gateway#67: its README.md, "W2S stream rotation"), copied into
// the generated ViewerService wrapper package by cross-test/rotation-clients/
// run.sh beside rotation_clients_fixture_test.go. The generated W2S clients of
// the client-only targets speak that wire to it, and it carries each W2S
// stream onto legs of the generated server's ViewerServiceRotating sibling, as
// the gateway does:
//
//   - SSE (server-streaming): `x-tacplus-session: new` opens a session and the
//     stream's first event is `event: session` (its id); a request with the id
//     and a fresh token is the session's next leg, refused before any event
//     (401/16 an unknown or ended session or a bad token, 403/7 another
//     subject); once it is admitted the stream it replaces sends its leg's
//     `last` and ends with `event: last` after the backend's own. No header, or
//     a backend without the sibling: the plain method, with no `event: session`.
//   - WebSocket (client-streaming, bidi): in place on one socket. A
//     `{"type":"rotate","authorization":…}` frame opens the next leg; the
//     gateway answers `{"type":"rotated"}` once the old leg is read to its
//     `last`, or a `rotated` frame with `error` and `code` when refused (12: a
//     stream that does not rotate).
//
// What it does not do: the gateway's own token check (the generated server's
// Authorizer checks every leg here, as the backend does behind the gateway),
// its routing across instances (one backend), or its per-frame validation
// beyond refusing a data frame whose token has expired. The gateway's own
// e2e_w2s_rotation and e2e_rotation_generated cover those (gateway#67, #68).

package rotationclients

import (
	"context"
	libBase64 "encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"example.com/rotationclients/tacplus/model/chassis/rotation"
	types "example.com/rotationclients/tacplus/model/types/svc/rotationclients"
	rotationpb "example.com/rotationclients/tacplus/model/types/sys/rotation"
)

// w2sRoute is one REST route of the fixture's service: its plain method and
// its streaming shape, as the gateway's ROUTES table has them.
type w2sRoute struct {
	plain          string
	client, server bool
}

var w2sRoutes = map[string]w2sRoute{
	"/rotationclients/ViewerService/SendTicks":     {plain: types.ViewerService_SendTicks_FullMethodName, client: true},
	"/rotationclients/ViewerService/GenerateTicks": {plain: types.ViewerService_GenerateTicks_FullMethodName, server: true},
	"/rotationclients/ViewerService/AssistTicks":   {plain: types.ViewerService_AssistTicks_FullMethodName, client: true, server: true},
}

// w2sGateway is the stand-in in front of one backend.
type w2sGateway struct {
	cc *grpc.ClientConn

	mu sync.Mutex
	// carriers: an SSE session's id → the carrier of its current leg. A
	// session is forgotten when its last leg ends.
	carriers        map[string]*sseCarrier
	opened, rotated int
}

// sseCarrier is one SSE response carrying a leg: cut is closed once the
// session's next leg is admitted.
type sseCarrier struct {
	cut  chan struct{}
	once sync.Once
}

func (c *sseCarrier) cutOver() { c.once.Do(func() { close(c.cut) }) }

// newW2SGateway serves the stand-in on a fresh loopback port in front of
// backend, and returns it and its base URL.
func newW2SGateway(t *testing.T, backend string) (*w2sGateway, string) {
	t.Helper()
	cc, err := grpc.NewClient(backend, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc.NewClient: %v", err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	g := &w2sGateway{cc: cc, carriers: map[string]*sseCarrier{}}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	srv := &http.Server{Handler: g, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })
	return g, "http://" + lis.Addr().String()
}

// legs reports the legs opened on the sibling since the last call, and the
// rotations among them, and clears both.
func (g *w2sGateway) legs() (opened, rotated int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	opened, rotated = g.opened, g.rotated
	g.opened, g.rotated = 0, 0
	return opened, rotated
}

func (g *w2sGateway) count(rotation bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.opened++
	if rotation {
		g.rotated++
	}
}

func (g *w2sGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	route, ok := w2sRoutes[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		if !route.client {
			http.Error(w, "a server stream is SSE", http.StatusBadRequest)
			return
		}
		// No Origin check: the clients here are not browsers.
		websocket.Server{
			Handshake: func(*websocket.Config, *http.Request) error { return nil },
			Handler:   func(conn *websocket.Conn) { g.carryWebSocket(conn, route) },
		}.ServeHTTP(w, r)
		return
	}
	if route.client {
		http.Error(w, "a client or bidi stream is a WebSocket", http.StatusBadRequest)
		return
	}
	g.carrySSE(w, r, route)
}

// ── legs ─────────────────────────────────────────────────────────────────────

// w2sLeg is one backend stream carrying a W2S stream: a leg of the sibling
// (session set), or the plain method (no session: nothing rotates).
type w2sLeg struct {
	st      grpc.ClientStream
	cancel  context.CancelFunc
	session string
	recv    chan legRecv
}

// legRecv is one envelope the leg read, or its end (io.EOF: OK).
type legRecv struct {
	env *rotationpb.Envelope
	err error
}

func (l *w2sLeg) rotates() bool { return l.session != "" }

// send sends e on the leg: on the plain method, a payload is the message and
// fin the half-close.
func (l *w2sLeg) send(e *rotationpb.Envelope) error {
	if l.rotates() {
		return l.st.SendMsg(e)
	}
	if e.GetFin() {
		return l.st.CloseSend()
	}
	m := new(types.Tick)
	if err := proto.Unmarshal(e.GetPayload(), m); err != nil {
		return err
	}
	return l.st.SendMsg(m)
}

// read moves the leg's envelopes to recv until it ends.
func (l *w2sLeg) read(ctx context.Context) {
	for {
		var r legRecv
		if l.rotates() {
			e := new(rotationpb.Envelope)
			if r.err = l.st.RecvMsg(e); r.err == nil {
				r.env = e
			}
		} else {
			m := new(types.Tick)
			if r.err = l.st.RecvMsg(m); r.err == nil {
				payload, err := proto.Marshal(m)
				r.env, r.err = &rotationpb.Envelope{Payload: payload}, err
			}
		}
		select {
		case l.recv <- r:
		case <-ctx.Done():
			return
		}
		if r.err != nil {
			return
		}
	}
}

func withAuthorization(ctx context.Context, authorization string) context.Context {
	if authorization == "" {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", authorization)
}

// openLeg opens a leg of route's sibling with authorization, joining session
// ("" opens one); it returns once the backend has attached it, or the
// backend's refusal.
func (g *w2sGateway) openLeg(ctx context.Context, route w2sRoute, authorization, joining string) (*w2sLeg, error) {
	sibling, ok := rotation.RotatingMethod(route.plain)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "no sibling")
	}
	lctx, cancel := context.WithCancel(withAuthorization(ctx, authorization))
	st, err := g.cc.NewStream(lctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, sibling)
	if err == nil {
		err = st.SendMsg(&rotationpb.Envelope{SessionId: joining})
	}
	first := new(rotationpb.Envelope)
	if err == nil {
		err = st.RecvMsg(first)
	}
	if err != nil {
		cancel()
		return nil, status.Convert(err).Err()
	}
	id := first.GetSessionId()
	if id == "" || (joining != "" && id != joining) || first.GetLast() || first.GetFin() || len(first.GetPayload()) > 0 {
		cancel()
		return nil, status.Error(codes.PermissionDenied, "")
	}
	l := &w2sLeg{st: st, cancel: cancel, session: id, recv: make(chan legRecv, 16)}
	go l.read(lctx)
	return l, nil
}

// openPlain opens route's plain method with authorization.
func (g *w2sGateway) openPlain(ctx context.Context, route w2sRoute, authorization string) (*w2sLeg, error) {
	lctx, cancel := context.WithCancel(withAuthorization(ctx, authorization))
	st, err := g.cc.NewStream(lctx, &grpc.StreamDesc{ClientStreams: route.client, ServerStreams: route.server}, route.plain)
	if err != nil {
		cancel()
		return nil, err
	}
	l := &w2sLeg{st: st, cancel: cancel, recv: make(chan legRecv, 16)}
	go l.read(lctx)
	return l, nil
}

// errorBody is the gateway's REST error body, with no description for a
// refused leg.
func errorBody(message string, code codes.Code) string {
	b, _ := json.Marshal(map[string]any{"error": message, "code": int(code)})
	return string(b)
}

// legEndBody is how the gateway ends a stream with its leg's error: its code
// kept on the sibling, the message alone on the plain method (as the
// gateway's plain path does).
func legEndBody(l *w2sLeg, err error) string {
	s := status.Convert(err)
	if !l.rotates() {
		b, _ := json.Marshal(map[string]string{"error": s.Message()})
		return string(b)
	}
	return errorBody(s.Message(), s.Code())
}

// tickJSON is a message as the gateway's REST JSON carries it.
func tickJSON(payload []byte) (string, error) {
	m := new(types.Tick)
	if err := proto.Unmarshal(payload, m); err != nil {
		return "", err
	}
	b, err := protojson.Marshal(m)
	return string(b), err
}

// ── SSE ──────────────────────────────────────────────────────────────────────

// refuse answers a refused leg before any event, as the gateway answers a
// gRPC error on REST.
func refuse(w http.ResponseWriter, err error) {
	code := status.Code(err)
	httpStatus := http.StatusInternalServerError
	switch code {
	case codes.Unauthenticated:
		httpStatus = http.StatusUnauthorized
	case codes.PermissionDenied:
		httpStatus = http.StatusForbidden
	case codes.InvalidArgument:
		httpStatus = http.StatusBadRequest
	case codes.Unavailable:
		httpStatus = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("grpc-status", strconv.Itoa(int(code)))
	w.WriteHeader(httpStatus)
	_, _ = io.WriteString(w, errorBody("", code))
}

func (g *w2sGateway) carrySSE(w http.ResponseWriter, r *http.Request, route w2sRoute) {
	authorization := r.Header.Get("Authorization")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	session := r.Header.Get("x-tacplus-session")
	var leg *w2sLeg
	switch session {
	case "":
		leg, err = g.openPlainSSE(ctx, route, authorization, body)
	case "new":
		leg, err = g.openSSE(ctx, route, authorization, body)
		if status.Code(err) == codes.Unimplemented {
			leg, err = g.openPlainSSE(ctx, route, authorization, body)
		}
	default:
		g.mu.Lock()
		current := g.carriers[session]
		g.mu.Unlock()
		if current == nil {
			refuse(w, status.Error(codes.Unauthenticated, ""))
			return
		}
		// trace: a rotation's leg carries no message, so no trace_id: the
		// session's request went on its opening leg.
		leg, err = g.openLeg(ctx, route, authorization, session)
		if err == nil {
			g.count(true)
		}
	}
	if err != nil {
		refuse(w, err)
		return
	}
	defer leg.cancel()

	var carrier *sseCarrier
	if leg.rotates() {
		carrier = &sseCarrier{cut: make(chan struct{})}
		g.mu.Lock()
		previous := g.carriers[leg.session]
		g.carriers[leg.session] = carrier
		g.mu.Unlock()
		// The session's next leg is admitted: the one it replaces cuts over.
		if previous != nil {
			previous.cutOver()
		}
		defer func() {
			g.mu.Lock()
			if g.carriers[leg.session] == carrier {
				delete(g.carriers, leg.session)
			}
			g.mu.Unlock()
		}()
	}

	flusher, _ := w.(http.Flusher)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	event := func(name, data string) bool {
		var b strings.Builder
		if name != "" {
			fmt.Fprintf(&b, "event: %s\n", name)
		}
		fmt.Fprintf(&b, "data: %s\n\n", data)
		if _, err := io.WriteString(w, b.String()); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	if leg.rotates() && !event("session", leg.session) {
		return
	}
	var cut <-chan struct{}
	if carrier != nil {
		cut = carrier.cut
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-cut:
			cut = nil
			_ = leg.send(&rotationpb.Envelope{Last: true})
			_ = leg.st.CloseSend()
		case r := <-leg.recv:
			switch {
			case errors.Is(r.err, io.EOF):
				return
			case r.err != nil:
				event("error", legEndBody(leg, r.err))
				return
			case r.env.GetLast():
				event("last", leg.session)
				return
			}
			data, err := tickJSON(r.env.GetPayload())
			if err != nil {
				event("error", errorBody("failed to serialize response: "+err.Error(), codes.Internal))
				return
			}
			if !event("", data) {
				return
			}
		}
	}
}

// openSSE opens a session on the sibling and sends it the request, then the
// request's half-close.
func (g *w2sGateway) openSSE(ctx context.Context, route w2sRoute, authorization string, body []byte) (*w2sLeg, error) {
	payload, err := requestPayload(body)
	if err != nil {
		return nil, err
	}
	leg, err := g.openLeg(ctx, route, authorization, "")
	if err != nil {
		return nil, err
	}
	g.count(false)
	if err := leg.send(&rotationpb.Envelope{Payload: payload}); err != nil {
		leg.cancel()
		return nil, status.Convert(err).Err()
	}
	if err := leg.send(&rotationpb.Envelope{Fin: true}); err != nil {
		leg.cancel()
		return nil, status.Convert(err).Err()
	}
	return leg, nil
}

func (g *w2sGateway) openPlainSSE(ctx context.Context, route w2sRoute, authorization string, body []byte) (*w2sLeg, error) {
	payload, err := requestPayload(body)
	if err != nil {
		return nil, err
	}
	leg, err := g.openPlain(ctx, route, authorization)
	if err != nil {
		return nil, err
	}
	if err := leg.send(&rotationpb.Envelope{Payload: payload}); err != nil {
		leg.cancel()
		return nil, status.Convert(err).Err()
	}
	if err := leg.send(&rotationpb.Envelope{Fin: true}); err != nil {
		leg.cancel()
		return nil, status.Convert(err).Err()
	}
	return leg, nil
}

func requestPayload(body []byte) ([]byte, error) {
	m := new(types.Tick)
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := protojson.Unmarshal(body, m); err != nil {
			return nil, status.Error(codes.InvalidArgument, "invalid request body: "+err.Error())
		}
	}
	return proto.Marshal(m)
}

// ── WebSocket ────────────────────────────────────────────────────────────────

// wsInbound is what the client sent: a message, a rotation (its
// authorization), or its half-close.
type wsInbound struct {
	payload       []byte
	rotate        bool
	authorization string
	fin           bool
	err           error
}

type wsFrame struct {
	Type          string          `json:"type"`
	Authorization string          `json:"authorization"`
	Message       json.RawMessage `json:"message"`
}

// tokenExpired: the bearer token's exp has passed (its signature is the
// backend's to check).
func tokenExpired(authorization string) bool {
	token := strings.TrimSpace(strings.TrimPrefix(authorization, "Bearer "))
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return true
	}
	raw, err := libBase64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return true
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp == 0 {
		return true
	}
	return time.Now().Unix() >= claims.Exp
}

func wsSend(conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return websocket.Message.Send(conn, string(b))
}

func wsSendError(conn *websocket.Conn, message string, code codes.Code) {
	_ = websocket.Message.Send(conn, errorBody(message, code))
}

// readWebSocket moves the client's frames to inbound until the socket ends.
func readWebSocket(conn *websocket.Conn, inbound chan<- wsInbound, done <-chan struct{}) {
	defer close(inbound)
	fin := false
	put := func(in wsInbound) bool {
		select {
		case inbound <- in:
			return true
		case <-done:
			return false
		}
	}
	for {
		var text string
		if err := websocket.Message.Receive(conn, &text); err != nil {
			if !fin {
				put(wsInbound{fin: true})
			}
			return
		}
		var f wsFrame
		if err := json.Unmarshal([]byte(text), &f); err != nil {
			put(wsInbound{err: fmt.Errorf("invalid WebSocket JSON frame: %w", err)})
			return
		}
		var in wsInbound
		switch {
		case f.Type == "rotate":
			in = wsInbound{rotate: true, authorization: f.Authorization}
		case fin:
			put(wsInbound{err: errors.New("only rotate frames may follow complete")})
			return
		case f.Type == "complete":
			fin = true
			in = wsInbound{fin: true}
		case f.Type == "message":
			if f.Authorization == "" || tokenExpired(f.Authorization) {
				put(wsInbound{err: errors.New("authenticated WebSocket message frames require a valid authorization")})
				return
			}
			payload, err := requestPayload(f.Message)
			if err != nil {
				put(wsInbound{err: err})
				return
			}
			in = wsInbound{payload: payload}
		default:
			put(wsInbound{err: fmt.Errorf("unknown WebSocket frame type: %q", f.Type)})
			return
		}
		if !put(in) {
			return
		}
	}
}

func (g *w2sGateway) carryWebSocket(conn *websocket.Conn, route w2sRoute) {
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var text string
	if err := websocket.Message.Receive(conn, &text); err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var start wsFrame
	if err := json.Unmarshal([]byte(text), &start); err != nil || start.Type != "start" || start.Authorization == "" {
		wsSendError(conn, "authenticated WebSocket streams require a start frame with authorization", codes.Unauthenticated)
		return
	}

	current, err := g.openLeg(ctx, route, start.Authorization, "")
	if status.Code(err) == codes.Unimplemented {
		current, err = g.openPlain(ctx, route, start.Authorization)
	} else if err == nil {
		g.count(false)
	}
	if err != nil {
		s := status.Convert(err)
		wsSendError(conn, s.Message(), s.Code())
		return
	}
	// The leg being cut over: read to its last before anything of current.
	var draining *w2sLeg
	defer func() {
		current.cancel()
		if draining != nil {
			draining.cancel()
		}
	}()

	inbound := make(chan wsInbound, 16)
	go readWebSocket(conn, inbound, ctx.Done())
	in := (<-chan wsInbound)(inbound)
	for {
		reading := current
		if draining != nil {
			reading = draining
		}
		select {
		case m, ok := <-in:
			switch {
			case !ok:
				in = nil
			case m.err != nil:
				wsSendError(conn, m.err.Error(), codes.InvalidArgument)
				return
			case m.fin:
				_ = current.send(&rotationpb.Envelope{Fin: true})
			case m.rotate:
				var refused error
				switch {
				case !current.rotates():
					refused = status.Error(codes.Unimplemented, "this stream does not rotate")
				case draining != nil:
					refused = status.Error(codes.FailedPrecondition, "a rotation is already in progress")
				default:
					next, err := g.openLeg(ctx, route, m.authorization, current.session)
					if err != nil {
						refused = err
						break
					}
					g.count(true)
					_ = current.send(&rotationpb.Envelope{Last: true})
					_ = current.st.CloseSend()
					draining, current = current, next
				}
				if refused != nil {
					s := status.Convert(refused)
					if wsSend(conn, map[string]any{"type": "rotated", "error": s.Message(), "code": int(s.Code())}) != nil {
						return
					}
				}
			default:
				_ = current.send(&rotationpb.Envelope{Payload: m.payload})
			}
		case r := <-reading.recv:
			switch {
			case errors.Is(r.err, io.EOF):
				if draining != nil {
					wsSendError(conn, "the backend ended a leg without its last", codes.Internal)
				}
				return
			case r.err != nil:
				_ = websocket.Message.Send(conn, legEndBody(reading, r.err))
				return
			case r.env.GetLast():
				if draining == nil {
					wsSendError(conn, "the backend cut over with no rotation", codes.Internal)
					return
				}
				draining.cancel()
				draining = nil
				if wsSend(conn, map[string]string{"type": "rotated"}) != nil {
					return
				}
				continue
			}
			data, err := tickJSON(r.env.GetPayload())
			if err != nil {
				wsSendError(conn, "failed to serialize response: "+err.Error(), codes.Internal)
				return
			}
			if websocket.Message.Send(conn, data) != nil {
				return
			}
		}
	}
}
