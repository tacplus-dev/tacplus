// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the WATCH runtime's per-delivery check (tacplus#1303). NOT
// generated: run.sh copies this file into the record-egress fixture's generated
// EgressVaultApi server package before `go test ./...`. Twin of
// WatchDeliverableTest.java and watch_deliverable_test.rs: the same six cases
// in each language that generates the WATCH runtime.
//
// It drives the REAL generated WatchVaultRows wrapper and its shared replay
// ring in-process, behind a fake handler whose WatchSource carries a
// Deliverable check the test flips:
//   - no check: every change is delivered;
//   - a change already in the ring that stops being deliverable is not replayed
//     to a resuming watcher: that watcher gets the relist signal (OUT_OF_RANGE)
//     instead, while a connected watcher goes on receiving later changes;
//   - a live change that is not deliverable when it reaches a watcher is not
//     sent: that watcher gets the relist signal instead.
//
// And for snapshot items (tacplus#1321), behind an ItemDeliverable check that
// models a soft-delete deadline on a clock the test sets:
//   - no item check: every snapshot item is delivered, an expired row included;
//   - a row whose deadline passes after the snapshot was read, while the
//     watcher is still slow to take an earlier item, is not sent: the watcher
//     gets the relist signal, with no later item and no snapshot_done;
//   - a clock that cannot tell withholds a row that has a deadline (fail closed).

package egressvault

import (
	"context"
	"iter"
	"sync"
	"testing"
	"time"

	"gitlab.com/example/dummy/egressvault/tacplus/model/chassis/collection"
	"gitlab.com/example/dummy/egressvault/tacplus/model/chassis/servicemanager"
	wrapperToken "gitlab.com/example/dummy/egressvault/tacplus/model/chassis/token"
	types "gitlab.com/example/dummy/egressvault/tacplus/model/types/services/egressvault"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	deliverSubject   = "spiffe://example.com/tenants/acme/users/alice"
	deliverNamespace = "/tenants/acme"
)

// deliverPlane is one scope's store: a live feed the test pushes changes into,
// and the set of revisions that are no longer deliverable.
type deliverPlane struct {
	EgressVaultApiHandler // nil: any other method panics
	scope                 string
	check                 bool
	feed                  chan *types.VaultWatchChange
	mu                    sync.Mutex
	expired               map[int64]bool
	// Snapshot rows (#1321), and their deadlines on the plane's clock, checked by
	// an ItemDeliverable when itemCheck is set.
	rows      []*types.VaultRow
	itemCheck bool
	deadlines map[string]int64
	now       int64
	clockOK   bool
	holdFirst bool // the watcher's transport is slow to take the first frame
}

func newDeliverPlane(scope string, check bool) *deliverPlane {
	return &deliverPlane{scope: scope, check: check, feed: make(chan *types.VaultWatchChange, 16), expired: map[int64]bool{},
		deadlines: map[string]int64{}, clockOK: true}
}

// newItemPlane: a snapshot of rows "a" (no deadline), "b" (deadline 100) and
// "c" (no deadline), with the clock at 50.
func newItemPlane(scope string, itemCheck bool) *deliverPlane {
	p := newDeliverPlane(scope, false)
	p.itemCheck = itemCheck
	p.rows = []*types.VaultRow{vaultRow("a"), vaultRow("b"), vaultRow("c")}
	p.deadlines["b"] = 100
	p.now = 50
	return p
}

func vaultRow(id string) *types.VaultRow {
	return &types.VaultRow{RowId: id, Namespace: deliverNamespace, Owner: deliverSubject}
}

func (p *deliverPlane) setClock(now int64, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now, p.clockOK = now, ok
}

// itemDeliverable: false once the row's deadline has passed, or when the clock
// cannot tell; a row with no deadline asks no clock.
func (p *deliverPlane) itemDeliverable(r *types.VaultRow) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, ok := p.deadlines[r.GetRowId()]
	if !ok {
		return true
	}
	return p.clockOK && p.now < d
}

func (p *deliverPlane) expire(rev int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expired[rev] = true
}

func (p *deliverPlane) WatchVaultRows(_ *servicemanager.Caller, _ *types.VaultWatchRequest) (*collection.WatchSource[types.VaultRow, types.VaultWatchChange], error) {
	src := &collection.WatchSource[types.VaultRow, types.VaultWatchChange]{
		Scope:    p.scope,
		Snapshot: func(yield func(*types.VaultRow, error) bool) {
			for _, r := range p.rows {
				if !yield(r, nil) {
					return
				}
			}
		},
		Revision: 0,
		Changes: func() iter.Seq2[*types.VaultWatchChange, error] {
			return func(yield func(*types.VaultWatchChange, error) bool) {
				for c := range p.feed {
					if !yield(c, nil) {
						return
					}
				}
			}
		},
	}
	if p.check {
		src.Deliverable = func(c *types.VaultWatchChange) bool {
			p.mu.Lock()
			defer p.mu.Unlock()
			return !p.expired[c.GetRevision()]
		}
	}
	if p.itemCheck {
		src.ItemDeliverable = p.itemDeliverable
	}
	return src, nil
}

func (p *deliverPlane) publish(rev int64) {
	p.feed <- &types.VaultWatchChange{
		Item:     &types.VaultRow{RowId: "row", Namespace: deliverNamespace, Owner: deliverSubject},
		Revision: rev,
	}
}

// deliverStream is one watcher's server stream: every frame sent is queued.
type deliverStream struct {
	grpc.ServerStream // nil: only Context and Send are used
	ctx               context.Context
	events            chan *types.VaultWatchEvent
	hold              chan struct{} // non-nil: the first Send returns only once it is closed
	sent              int           // frames sent; touched only by the wrapper's goroutine
}

func (s *deliverStream) Context() context.Context { return s.ctx }

func (s *deliverStream) Send(e *types.VaultWatchEvent) error {
	s.events <- e
	s.sent++
	if s.hold != nil && s.sent == 1 {
		<-s.hold
	}
	return nil
}

// deliverWatcher is one call of the wrapper's WatchVaultRows, running.
type deliverWatcher struct {
	stream *deliverStream
	done   chan error
}

func watchFrom(t *testing.T, p *deliverPlane, from int64) *deliverWatcher {
	t.Helper()
	w := NewEgressVaultApi(p)
	tok := wrapperToken.NewImmutableToken(nil).SetSubject(deliverSubject).SetNamespace(deliverNamespace)
	w.SetAuthenticateFunc(func(context.Context) (*wrapperToken.TokenWrapper, error) { return tok, nil })
	s := &deliverStream{ctx: context.Background(), events: make(chan *types.VaultWatchEvent, 16)}
	if p.holdFirst {
		s.hold = make(chan struct{})
	}
	dw := &deliverWatcher{stream: s, done: make(chan error, 1)}
	go func() { dw.done <- w.WatchVaultRows(&types.VaultWatchRequest{FromRevision: from}, s) }()
	return dw
}

func (w *deliverWatcher) next(t *testing.T, what string) *types.VaultWatchEvent {
	t.Helper()
	select {
	case e := <-w.stream.events:
		return e
	case err := <-w.done:
		t.Fatalf("%s: the watch ended (%v) instead of sending a frame", what, err)
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no frame within 10s", what)
	}
	return nil
}

func (w *deliverWatcher) wantDelta(t *testing.T, rev int64) {
	t.Helper()
	e := w.next(t, "delta")
	if e.GetDelta().GetRevision() != rev {
		t.Fatalf("want delta at revision %d, got %v", rev, e)
	}
}

func (w *deliverWatcher) wantItem(t *testing.T, id string) {
	t.Helper()
	e := w.next(t, "snapshot_item "+id)
	if e.GetSnapshotItem().GetRowId() != id {
		t.Fatalf("want snapshot_item %q, got %v", id, e)
	}
}

func (w *deliverWatcher) wantSnapshotDone(t *testing.T) {
	t.Helper()
	e := w.next(t, "snapshot_done")
	if _, ok := e.GetEvent().(*types.VaultWatchEvent_SnapshotDone); !ok || e.GetSnapshotDone() != 0 {
		t.Fatalf("want snapshot_done 0, got %v", e)
	}
}

// wantRelist: the watch ends OUT_OF_RANGE with the relist message, having sent
// no further frame.
func (w *deliverWatcher) wantRelist(t *testing.T, what string) {
	t.Helper()
	select {
	case e := <-w.stream.events:
		t.Fatalf("%s: a change that is not deliverable reached the watcher: %v", what, e)
	case err := <-w.done:
		if status.Code(err) != codes.OutOfRange || err.Error() != collection.ErrRelist.Error() {
			t.Fatalf("%s: want the relist signal %v, got %v", what, collection.ErrRelist, err)
		}
		select {
		case e := <-w.stream.events:
			t.Fatalf("%s: a frame was sent with the relist signal: %v", what, e)
		default:
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no relist signal within 10s", what)
	}
}

func TestWatchDeliverable_NoCheckDeliversEveryChange(t *testing.T) {
	p := newDeliverPlane("t1303-go-nocheck", false)
	defer close(p.feed)
	a := watchFrom(t, p, 0)
	a.wantSnapshotDone(t)
	p.publish(1)
	a.wantDelta(t, 1)
	p.publish(2)
	a.wantDelta(t, 2)
}

func TestWatchDeliverable_BufferedChangeIsNotReplayed(t *testing.T) {
	p := newDeliverPlane("t1303-go-replay", true)
	defer close(p.feed)
	a := watchFrom(t, p, 0)
	a.wantSnapshotDone(t)
	p.publish(1)
	a.wantDelta(t, 1)
	p.publish(2)
	a.wantDelta(t, 2)
	// Revision 2 is in the ring, held there by watcher a. It stops being
	// deliverable: a watcher resuming after revision 1 must relist, never see it.
	p.expire(2)
	b := watchFrom(t, p, 1)
	b.wantRelist(t, "resume after revision 1")
	// A watcher that already had revision 2 is not affected.
	p.publish(3)
	a.wantDelta(t, 3)
}

func TestWatchDeliverable_LiveChangeIsCheckedBeforeSend(t *testing.T) {
	p := newDeliverPlane("t1303-go-live", true)
	defer close(p.feed)
	a := watchFrom(t, p, 0)
	a.wantSnapshotDone(t)
	p.publish(1)
	a.wantDelta(t, 1)
	p.expire(2)
	p.publish(2)
	a.wantRelist(t, "live revision 2")
}

func TestWatchDeliverable_NoItemCheckDeliversEverySnapshotItem(t *testing.T) {
	p := newItemPlane("t1321-go-noitemcheck", false)
	defer close(p.feed)
	p.setClock(100, true) // row b is past its deadline: with no check, it still goes out
	a := watchFrom(t, p, 0)
	a.wantItem(t, "a")
	a.wantItem(t, "b")
	a.wantItem(t, "c")
	a.wantSnapshotDone(t)
}

func TestWatchDeliverable_SnapshotItemPastDeadlineAtSendIsWithheld(t *testing.T) {
	p := newItemPlane("t1321-go-itemdeadline", true)
	defer close(p.feed)
	p.holdFirst = true
	a := watchFrom(t, p, 0)
	// Both rows were deliverable when the snapshot was read. The transport takes
	// row a slowly, and row b's deadline passes meanwhile.
	a.wantItem(t, "a")
	p.setClock(100, true)
	close(a.stream.hold)
	a.wantRelist(t, "row b past its deadline")
}

func TestWatchDeliverable_SnapshotItemWithheldWhenClockCannotTell(t *testing.T) {
	p := newItemPlane("t1321-go-itemclock", true)
	defer close(p.feed)
	p.setClock(0, false)
	a := watchFrom(t, p, 0)
	a.wantItem(t, "a") // no deadline: asks no clock
	a.wantRelist(t, "row b with a clock that cannot tell")
}
