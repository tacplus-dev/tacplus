// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package memberport

// The member port's in-process form (tacplus#1222): ListenHandler hands each
// admitted session to the application, Open opens one, and the bytes never
// touch a loopback socket, over the same wire, admission, rotation, expiry
// and faults as Listen and Forward. The Go twin of
// MemberPortInProcessTest.java.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
)

// inProcess is a ListenHandler's address and the sessions its handler was given.
type inProcess struct {
	addr     *net.TCPAddr
	sessions chan *ByteSession
	calls    atomic.Int32
}

func (fx *fixture) serveInProcess(p *MemberPort) *inProcess {
	fx.t.Helper()
	in := &inProcess{sessions: make(chan *ByteSession, 64)}
	addr, err := p.ListenHandler("127.0.0.1:0", func(s *ByteSession) {
		in.calls.Add(1)
		fx.t.Cleanup(func() { _ = s.Close() })
		in.sessions <- s
	})
	if err != nil {
		fx.t.Fatalf("ListenHandler: %v", err)
	}
	in.addr = addr
	return in
}

func (in *inProcess) next(t *testing.T) *ByteSession {
	t.Helper()
	select {
	case s := <-in.sessions:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("the handler was not given the session within 10s")
		return nil
	}
}

func (fx *fixture) open(p *MemberPort, remote *net.TCPAddr) *ByteSession {
	fx.t.Helper()
	s, err := p.Open(remote.String())
	if err != nil {
		fx.t.Fatalf("Open: %v", err)
	}
	fx.t.Cleanup(func() { _ = s.Close() })
	return s
}

// receiveAll reads r to EOF, checking every byte against seed's stream.
func receiveAll(r io.Reader, seed int64) peerResult {
	stream := newPeerStream(seed)
	buf := make([]byte, 16*1024)
	var received int64
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if bad := stream.check(buf[:n]); bad >= 0 {
				return peerResult{received: received + int64(n), firstMismatch: received + int64(bad)}
			}
			received += int64(n)
		}
		if err == io.EOF {
			return peerResult{received: received, firstMismatch: -1}
		}
		if err != nil {
			return peerResult{received: received, firstMismatch: -1, err: err.Error()}
		}
	}
}

// both sends sendBytes of sendSeed on s while it receives expectSeed's stream.
func both(s *ByteSession, sendSeed, sendBytes, expectSeed int64, maxChunk int, pause time.Duration) peerResult {
	sendErr := make(chan error, 1)
	go func() { sendErr <- peerSend(s, sendSeed, sendBytes, maxChunk, pause) }()
	r := receiveAll(s, expectSeed)
	if err := <-sendErr; r.err == "" && err != nil {
		r.err = "send failed: " + err.Error()
	}
	return r
}

// dropped reads s until it fails; nil when that is the drop error within timeout.
func readDropped(s *ByteSession, timeout time.Duration) error {
	failed := make(chan error, 1)
	go func() {
		buf := make([]byte, 16*1024)
		for {
			if _, err := s.Read(buf); err != nil {
				failed <- err
				return
			}
		}
	}()
	select {
	case err := <-failed:
		if err == io.EOF || !errors.Is(err, ErrSessionDropped) {
			return fmt.Errorf("the read fails with the drop error, got %v", err)
		}
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("the read did not fail within %v", timeout)
	}
}

// readsDrop fails the test unless reading s fails with the drop error within timeout.
func readsDrop(t *testing.T, s *ByteSession, what string, timeout time.Duration) {
	t.Helper()
	if err := readDropped(s, timeout); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func TestMemberPortInProcessBytesCrossBothWaysAtOnceAcrossSeveralTokenLifetimes(t *testing.T) {
	fx := newFixture(t)
	am, bm := newMinter(fx.fleet, tenantX, 3, 2), newMinter(fx.fleet, tenantX, 3, 2)
	a := fx.memberWith(am.token, certRef(fx.fleet.leaf(t, tenantX, testSvc, "Ed25519")), fx.fleet.lookup)
	b := fx.memberWith(bm.token, certRef(fx.fleet.leaf(t, tenantX, testSvc, "Ed25519")), fx.fleet.lookup)
	in := fx.serveInProcess(b)
	start := time.Now()
	client := fx.open(a, in.addr)
	server := in.next(t)
	serverResult := make(chan peerResult, 1)
	go func() { serverResult <- both(server, 21, 800_000, 22, 4096, 20*time.Millisecond) }()
	r := both(client, 22, 800_000, 21, 4096, 20*time.Millisecond)
	elapsed := time.Since(start)
	if !r.ok(800_000) {
		t.Fatalf("client: no loss, duplication or reordering: %v", r)
	}
	select {
	case sr := <-serverResult:
		if !sr.ok(800_000) {
			t.Fatalf("server: %v", sr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the server side did not finish")
	}
	if elapsed < 6500*time.Millisecond {
		t.Fatalf("the session must outlive two token lifetimes, took %v", elapsed)
	}
	if got := in.calls.Load(); got != 1 {
		t.Fatalf("one byte session: the handler was called %d times", got)
	}
	if got := am.mints.Load(); got < 3 {
		t.Fatalf("the client rotated onto new tokens: %d mints", got)
	}
}

func TestMemberPortInProcessPeersWithoutAValidMemberTokenAreRefusedAndNeverHandled(t *testing.T) {
	fx := newFixture(t)
	in := fx.serveInProcess(fx.member(tenantX))
	conn := fx.rawConn(in.addr)
	for _, c := range []struct {
		what, token string
		code        codes.Code
	}{
		{"no token", "", codes.Unauthenticated},
		{"garbage token", "not-a-token", codes.Unauthenticated},
		{"tenant Y's token", fx.fleet.mint(testSvc, tenantY, testAud, 300), codes.PermissionDenied},
	} {
		r := fx.raw(conn, c.token)
		r.send(openChunk()).send(dataChunk(1, 2, 3))
		assertRefused(t, c.code, r.status(5*time.Second), c.what)
	}
	if _, err := fx.member(tenantY).Open(in.addr.String()); err == nil {
		t.Fatal("a member of tenant Y cannot open a session to tenant X's")
	}
	time.Sleep(200 * time.Millisecond)
	if got := in.calls.Load(); got != 0 {
		t.Fatalf("a refused stream never reaches the handler: called %d times", got)
	}
}

func TestMemberPortInProcessASessionReachingItsTokensExpUnrotatedIsDropped(t *testing.T) {
	fx := newFixture(t)
	stuck := newMinter(fx.fleet, tenantX, 3, 1)
	a := fx.memberWith(stuck.token, certRef(fx.fleet.leaf(t, tenantX, testSvc, "Ed25519")), fx.fleet.lookup)
	in := fx.serveInProcess(fx.member(tenantX))
	start := time.Now()
	_, _ = stuck.token()
	stuck.neverRenew.Store(true)
	client := fx.open(a, in.addr)
	server := in.next(t)
	if _, err := client.Write([]byte{1, 2, 3}); err != nil {
		t.Fatalf("the session works until exp: %v", err)
	}
	got := make([]byte, 3)
	if _, err := io.ReadFull(server, got); err != nil || !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("the session works until exp: %v %v", got, err)
	}
	serverDropped := make(chan error, 1)
	go func() { serverDropped <- readDropped(server, 8*time.Second) }()
	readsDrop(t, client, "the opened side", 8*time.Second)
	if elapsed := time.Since(start); elapsed < 1500*time.Millisecond || elapsed > 4500*time.Millisecond {
		t.Fatalf("dropped at the token's exp, not before or long after: %v after the mint", elapsed)
	}
	if err := <-serverDropped; err != nil {
		t.Fatalf("the served side: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the served side drops with it: %v after the mint", elapsed)
	}
}

func TestMemberPortInProcessASlowReaderStallsTheWriterInsteadOfBuffering(t *testing.T) {
	fx := newFixture(t)
	in := fx.serveInProcess(fx.member(tenantX))
	client := fx.open(fx.member(tenantX), in.addr)
	server := in.next(t)
	const total = 32 * mib
	var written atomic.Int64
	writerDone := make(chan error, 1)
	go func() {
		stream := newPeerStream(71)
		buf := make([]byte, 64*1024)
		for written.Load() < total {
			n := min(int64(len(buf)), total-written.Load())
			stream.fill(buf[:n])
			if _, err := client.Write(buf[:n]); err != nil {
				writerDone <- err
				return
			}
			written.Add(n)
		}
		writerDone <- client.CloseWrite()
	}()
	time.Sleep(2 * time.Second)
	stalled := written.Load()
	time.Sleep(time.Second)
	if now := written.Load(); now != stalled {
		t.Fatalf("a stalled reader stalls the writer: %d bytes written, then %d", stalled, now)
	}
	if stalled >= 4*mib {
		t.Fatalf("a stalled reader must stall the writer, not buffer: %d bytes written of %d", stalled, total)
	}
	select {
	case err := <-writerDone:
		t.Fatalf("the writer finished while nothing read: %v", err)
	default:
	}
	if r := receiveAll(server, 71); !r.ok(total) {
		t.Fatalf("every byte arrives, in order: %v", r)
	}
	if err := <-writerDone; err != nil {
		t.Fatalf("writer: %v", err)
	}
}

func TestMemberPortInProcessAndLoopbackFormsShareOneWire(t *testing.T) {
	fx := newFixture(t)
	// An in-process server, a loopback client.
	in := fx.serveInProcess(fx.member(tenantX))
	fwd := fx.forward(fx.member(tenantX), in.addr)
	clientResult := make(chan peerResult, 1)
	go func() { clientResult <- exchange(fwd, 51, mib+3, 52) }()
	if r := both(in.next(t), 52, mib+5, 51, 16*1024, 0); !r.ok(mib + 3) {
		t.Fatalf("in-process server: %v", r)
	}
	if r := <-clientResult; !r.ok(mib + 5) {
		t.Fatalf("loopback client: %v", r)
	}
	// A loopback server, an in-process client.
	echo := fx.echo()
	s := fx.open(fx.member(tenantX), fx.listen(fx.member(tenantX), echo.address()))
	if r := both(s, 61, mib+7, 61, 16*1024, 0); !r.ok(mib + 7) {
		t.Fatalf("in-process client through an echo: %v", r)
	}
	if got := echo.accepted.Load(); got != 1 {
		t.Fatalf("one session dials the target once: %d", got)
	}
}

func TestMemberPortInProcessCloseWriteSendsFinAndTheOtherDirectionStillFlows(t *testing.T) {
	fx := newFixture(t)
	in := fx.serveInProcess(fx.member(tenantX))
	client := fx.open(fx.member(tenantX), in.addr)
	server := in.next(t)
	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite: %v", err)
	}
	if _, err := client.Write([]byte("more")); err == nil {
		t.Fatal("a write after CloseWrite fails")
	}
	got, err := io.ReadAll(server)
	if err != nil || string(got) != "hello" {
		t.Fatalf("the server reads the bytes, then EOF: %q %v", got, err)
	}
	sent := make(chan error, 1)
	go func() { sent <- peerSend(server, 81, mib, 16*1024, 0) }()
	if r := receiveAll(client, 81); !r.ok(mib) {
		t.Fatalf("the other direction flows after the fin: %v", r)
	}
	if err := <-sent; err != nil {
		t.Fatalf("server send: %v", err)
	}
}

func TestMemberPortInProcessCloseDropsTheSessionOnBothSides(t *testing.T) {
	fx := newFixture(t)
	b := fx.member(tenantX)
	in := fx.serveInProcess(b)
	a := fx.member(tenantX)

	// The opener closes: the served side's read fails, and its own.
	client := fx.open(a, in.addr)
	server := in.next(t)
	_ = client.Close()
	readsDrop(t, client, "the closed side", time.Second)
	if _, err := client.Write([]byte{1}); !errors.Is(err, ErrSessionDropped) {
		t.Fatalf("a write after Close fails with the drop error: %v", err)
	}
	readsDrop(t, server, "the served side, after the opener's Close", 5*time.Second)

	// The served side closes: the opener's read fails.
	client = fx.open(a, in.addr)
	server = in.next(t)
	_ = server.Close()
	readsDrop(t, client, "the opener, after the served side's Close", 5*time.Second)

	// The port closes: its own sessions, and their peers, are dropped.
	client = fx.open(a, in.addr)
	server = in.next(t)
	a.Close()
	readsDrop(t, client, "the closed port's own session", time.Second)
	readsDrop(t, server, "the peer of the closed port's session", 5*time.Second)
	if _, err := a.Open(in.addr.String()); err == nil {
		t.Fatal("a closed port opens nothing")
	}

	// A member of another tenant never connects.
	y := fx.serveInProcess(fx.member(tenantY))
	if _, err := fx.member(tenantX).Open(y.addr.String()); err == nil {
		t.Fatal("Open to a member of another tenant fails")
	}
	time.Sleep(200 * time.Millisecond)
	if got := y.calls.Load(); got != 0 {
		t.Fatalf("another tenant's handler is never called: %d", got)
	}
}
