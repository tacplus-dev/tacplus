// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the WATCH runtime's per-delivery check (tacplus#1303). NOT
// generated: run.sh copies this file into the record-egress fixture's generated
// chassis/grpcserver package (for Authorizer's audience) and runs it as a
// main-method self-test. Twin of watch_deliverable_test.go and
// watch_deliverable_test.rs: the same six cases in each language that
// generates the WATCH runtime.
//
// It drives the REAL generated EgressVaultApi.watchVaultRows wrapper and its
// shared replay ring in-process, behind the real Authorizer over a real signed
// token, with a fake handler whose WatchSource carries a deliverable check the
// test flips:
//   - no check: every change is delivered;
//   - a change already in the ring that stops being deliverable is not replayed
//     to a resuming watcher: that watcher gets the relist signal (OUT_OF_RANGE)
//     instead, while a connected watcher goes on receiving later changes;
//   - a change that stops being deliverable while its frame waits for the
//     transport to be ready is not sent: the watcher gets the relist signal.
//
// And for snapshot items (tacplus#1321), behind an itemDeliverable check that
// models a soft-delete deadline on a clock the test sets:
//   - no item check: every snapshot item is delivered, an expired row included;
//   - a row whose deadline passes after the snapshot was read, while the
//     watcher's transport is not ready, is not sent: the watcher gets the
//     relist signal, with no later item and no snapshot_done;
//   - a clock that cannot tell withholds a row that has a deadline (fail closed).

package com.gitlab.example.dummy.egressvault.model.chassis.grpcserver;

import com.gitlab.example.dummy.egressvault.model.chassis.collection.CollectionRuntime;
import com.gitlab.example.dummy.egressvault.model.chassis.key.ImmutableKey;
import com.gitlab.example.dummy.egressvault.model.chassis.key.KeyHelpers;
import com.gitlab.example.dummy.egressvault.model.chassis.servicemanager.Auth;
import com.gitlab.example.dummy.egressvault.model.chassis.token.TokenWrapper;
import com.gitlab.example.dummy.egressvault.model.s2sm.internal.grpc.servers.services.egressvault.EgressVaultApi;
import com.gitlab.example.dummy.egressvault.model.types.services.egressvault.Egressvault;
import com.gitlab.example.dummy.egressvault.model.types.sys.jwk.JwkOuterClass;
import com.gitlab.example.dummy.egressvault.model.types.sys.key.KeyOuterClass;

import io.grpc.Context;
import io.grpc.Status;
import io.grpc.stub.ServerCallStreamObserver;

import java.lang.reflect.Proxy;
import java.util.Base64;
import java.util.Collections;
import java.util.HashSet;
import java.util.Iterator;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;

public class WatchDeliverableTest {
    private static final String NAMESPACE = "/tenants/acme";
    private static final String SUBJECT = "spiffe://example.com/tenants/acme/services/egressvault";

    private static int failures = 0;

    private static void fail(String message) {
        System.err.println("FAIL: " + message);
        failures++;
    }

    private static ImmutableKey key;
    private static JwkOuterClass.Jwk jwk;

    /** One scope's store: a live feed the test pushes changes into, and the revisions no longer deliverable. */
    private static final class Plane {
        final String scope;
        final boolean check;
        final BlockingQueue<Egressvault.VaultWatchChange> feed = new LinkedBlockingQueue<>();
        final Set<Long> expired = Collections.synchronizedSet(new HashSet<>());
        final EgressVaultApi api;
        // Snapshot rows (#1321): "a" (no deadline), "b" (deadline 100) and "c" (no
        // deadline) when rows is set, checked by an itemDeliverable when itemCheck is set.
        boolean rows;
        boolean itemCheck;
        volatile long now = 50;
        volatile boolean clockOk = true;

        Plane(String scope, boolean check) {
            this.scope = scope;
            this.check = check;
            Authorizer authorizer = new Authorizer(sink -> sink.update(Map.of(jwk.getKid(), jwk)));
            api = new EgressVaultApi(handler(this), authorizer);
            api.setAuthenticateFunc((EgressVaultApi.Authenticator) ns ->
                    Authorizer.identityClaims(authorizer.authenticateWithToken(Authorizer.AUTH_HEADER_CTX_KEY.get())));
        }

        CollectionRuntime.WatchSource<Egressvault.VaultRow, Egressvault.VaultWatchChange> source() {
            Iterator<Egressvault.VaultWatchChange> changes = new Iterator<>() {
                @Override public boolean hasNext() { return true; }
                @Override public Egressvault.VaultWatchChange next() {
                    try {
                        return feed.take();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        throw new IllegalStateException(e);
                    }
                }
            };
            Iterator<Egressvault.VaultRow> snapshot = rows
                    ? java.util.List.of(row("a"), row("b"), row("c")).iterator()
                    : Collections.<Egressvault.VaultRow>emptyIterator();
            return new CollectionRuntime.WatchSource<>(scope, snapshot, 0L,
                    () -> changes, null, null, check ? c -> !expired.contains(c.getRevision()) : null,
                    itemCheck ? this::itemDeliverable : null);
        }

        /** False once the row's deadline has passed, or when the clock cannot tell; a row with no deadline asks no clock. */
        boolean itemDeliverable(Egressvault.VaultRow r) {
            if (!r.getRowId().equals("b")) {
                return true;
            }
            return clockOk && now < 100;
        }

        static Egressvault.VaultRow row(String id) {
            return Egressvault.VaultRow.newBuilder().setRowId(id).setNamespace(NAMESPACE).setOwner(SUBJECT).build();
        }

        void publish(long revision) {
            feed.add(Egressvault.VaultWatchChange.newBuilder()
                    .setItem(Egressvault.VaultRow.newBuilder().setRowId("row").setNamespace(NAMESPACE).setOwner(SUBJECT))
                    .setRevision(revision).build());
        }
    }

    /** A handler implementing only watchVaultRows; any other method throws. */
    private static EgressVaultApi.EgressVaultApiHandler handler(Plane plane) {
        return (EgressVaultApi.EgressVaultApiHandler) Proxy.newProxyInstance(
                WatchDeliverableTest.class.getClassLoader(),
                new Class<?>[] {EgressVaultApi.EgressVaultApiHandler.class},
                (proxy, method, args) -> {
                    if (method.getName().equals("watchVaultRows")) {
                        return plane.source();
                    }
                    throw new UnsupportedOperationException(method.getName());
                });
    }

    /** One watcher's server call: frames and the end are queued; readiness is the test's. */
    private static final class Watcher extends ServerCallStreamObserver<Egressvault.VaultWatchEvent> {
        final BlockingQueue<Object> frames = new LinkedBlockingQueue<>();
        volatile boolean ready = true;
        volatile Runnable onReady = () -> {};
        // Not ready again once the first frame is out; counted down when the
        // wrapper next finds the transport not ready, i.e. it waits for it.
        volatile boolean unreadyAfterFirst;
        final java.util.concurrent.CountDownLatch waiting = new java.util.concurrent.CountDownLatch(1);

        @Override public void onNext(Egressvault.VaultWatchEvent value) {
            frames.add(value);
            if (unreadyAfterFirst) {
                unreadyAfterFirst = false;
                ready = false;
            }
        }
        @Override public void onError(Throwable t) { frames.add(t); }
        @Override public void onCompleted() { frames.add("completed"); }
        @Override public boolean isCancelled() { return false; }
        @Override public void setOnCancelHandler(Runnable r) {}
        @Override public void setCompression(String c) {}
        @Override public boolean isReady() {
            if (!ready) {
                waiting.countDown();
            }
            return ready;
        }
        @Override public void setOnReadyHandler(Runnable r) { onReady = r; }
        @Override public void disableAutoInboundFlowControl() {}
        @Override public void request(int n) {}
        @Override public void setMessageCompression(boolean enable) {}

        void becomeReady() {
            ready = true;
            onReady.run();
        }

        Object next(String what) throws InterruptedException {
            Object frame = frames.poll(10, TimeUnit.SECONDS);
            if (frame == null) {
                fail(what + ": nothing within 10s");
            }
            return frame;
        }

        void wantSnapshotDone() throws InterruptedException {
            Object f = next("snapshot_done");
            if (!(f instanceof Egressvault.VaultWatchEvent e) || !e.hasSnapshotDone() || e.getSnapshotDone() != 0) {
                fail("want snapshot_done 0, got " + f);
            }
        }

        void wantItem(String id) throws InterruptedException {
            Object f = next("snapshot_item " + id);
            if (!(f instanceof Egressvault.VaultWatchEvent e) || !e.hasSnapshotItem() || !e.getSnapshotItem().getRowId().equals(id)) {
                fail("want snapshot_item " + id + ", got " + f);
            }
        }

        void wantDelta(long revision) throws InterruptedException {
            Object f = next("delta " + revision);
            if (!(f instanceof Egressvault.VaultWatchEvent e) || !e.hasDelta() || e.getDelta().getRevision() != revision) {
                fail("want delta at revision " + revision + ", got " + f);
            }
        }

        /** The watch ends OUT_OF_RANGE with the relist message, having sent no further frame. */
        void wantRelist(String what) throws InterruptedException {
            Object f = next(what);
            if (f == null) {
                return;
            }
            if (!(f instanceof Throwable t)) {
                fail(what + ": a change that is not deliverable reached the watcher: " + f);
                return;
            }
            Status s = Status.fromThrowable(t);
            Status want = Status.fromThrowable(CollectionRuntime.relist());
            if (s.getCode() != want.getCode() || !want.getDescription().equals(s.getDescription())) {
                fail(what + ": want the relist signal " + want + ", got " + s);
            }
            Object after = frames.poll(200, TimeUnit.MILLISECONDS);
            if (after != null) {
                fail(what + ": a frame followed the relist signal: " + after);
            }
        }
    }

    private static String bearer() throws Exception {
        TokenWrapper tok = TokenWrapper.create()
                .setIssuer("test-issuer")
                .setAudience(Authorizer.SERVICE_NAME)
                .setExpiration(System.currentTimeMillis() / 1000 + 3600)
                .setNamespace(NAMESPACE)
                .setSubType("service")
                .setSubject(SUBJECT);
        tok.sign(key);
        return "Bearer " + tok.getBase64();
    }

    private static Watcher watchFrom(Plane plane, long from) throws Exception {
        return watchFrom(plane, from, false);
    }

    private static Watcher watchFrom(Plane plane, long from, boolean unreadyAfterFirst) throws Exception {
        Watcher w = new Watcher();
        w.unreadyAfterFirst = unreadyAfterFirst;
        Context ctx = Auth.withVerifiedTokenSlot(Context.ROOT).withValue(Authorizer.AUTH_HEADER_CTX_KEY, bearer());
        ctx.run(() -> plane.api.watchVaultRows(Egressvault.VaultWatchRequest.newBuilder().setFromRevision(from).build(), w));
        return w;
    }

    private static void noCheckDeliversEveryChange() throws Exception {
        Plane p = new Plane("t1303-java-nocheck", false);
        Watcher a = watchFrom(p, 0);
        a.wantSnapshotDone();
        p.publish(1);
        a.wantDelta(1);
        p.publish(2);
        a.wantDelta(2);
    }

    private static void bufferedChangeIsNotReplayed() throws Exception {
        Plane p = new Plane("t1303-java-replay", true);
        Watcher a = watchFrom(p, 0);
        a.wantSnapshotDone();
        p.publish(1);
        a.wantDelta(1);
        p.publish(2);
        a.wantDelta(2);
        // Revision 2 is in the ring, held there by watcher a. It stops being
        // deliverable: a watcher resuming after revision 1 must relist, never see it.
        p.expired.add(2L);
        Watcher b = watchFrom(p, 1);
        b.wantRelist("resume after revision 1");
        // A watcher that already had revision 2 is not affected.
        p.publish(3);
        a.wantDelta(3);
    }

    private static void changeIsCheckedWhenTheTransportIsReady() throws Exception {
        Plane p = new Plane("t1303-java-ready", true);
        Watcher a = watchFrom(p, 0);
        a.wantSnapshotDone();
        p.publish(1);
        a.wantDelta(1);
        // The transport is not ready: revision 2, deliverable when it leaves the
        // ring, waits for it. It stops being deliverable meanwhile.
        a.ready = false;
        p.publish(2);
        Thread.sleep(300);
        p.expired.add(2L);
        a.becomeReady();
        a.wantRelist("revision 2 after the transport waited");
    }

    private static Plane itemPlane(String scope, boolean itemCheck) {
        Plane p = new Plane(scope, false);
        p.rows = true;
        p.itemCheck = itemCheck;
        return p;
    }

    private static void noItemCheckDeliversEverySnapshotItem() throws Exception {
        Plane p = itemPlane("t1321-java-noitemcheck", false);
        p.now = 100; // row b is past its deadline: with no check, it still goes out
        Watcher a = watchFrom(p, 0);
        a.wantItem("a");
        a.wantItem("b");
        a.wantItem("c");
        a.wantSnapshotDone();
    }

    private static void snapshotItemPastDeadlineAtSendIsWithheld() throws Exception {
        Plane p = itemPlane("t1321-java-itemdeadline", true);
        // Every row was deliverable when the snapshot was read. Once row a is out
        // the transport is not ready, and row b's deadline passes while the
        // wrapper waits to send it.
        Watcher a = watchFrom(p, 0, true);
        a.wantItem("a");
        if (!a.waiting.await(10, TimeUnit.SECONDS)) {
            fail("the wrapper never waited for the transport after row a");
        }
        p.now = 100;
        a.becomeReady();
        a.wantRelist("row b past its deadline");
    }

    private static void snapshotItemWithheldWhenClockCannotTell() throws Exception {
        Plane p = itemPlane("t1321-java-itemclock", true);
        p.clockOk = false;
        Watcher a = watchFrom(p, 0);
        a.wantItem("a"); // no deadline: asks no clock
        a.wantRelist("row b with a clock that cannot tell");
    }

    public static void main(String[] args) throws Exception {
        key = ImmutableKey.from(KeyHelpers.newEd25519Key());
        byte[] spki = key.getPublicKey().getEncoded();
        byte[] raw = new byte[32];
        System.arraycopy(spki, spki.length - 32, raw, 0, 32);
        jwk = JwkOuterClass.Jwk.newBuilder()
                .setKid(key.getProto().getId())
                .setKty(KeyOuterClass.KeyType.KEY_TYPE_OKP)
                .setCrv("Ed25519")
                .setX(Base64.getUrlEncoder().withoutPadding().encodeToString(raw))
                .build();

        noCheckDeliversEveryChange();
        bufferedChangeIsNotReplayed();
        changeIsCheckedWhenTheTransportIsReady();
        noItemCheckDeliversEverySnapshotItem();
        snapshotItemPastDeadlineAtSendIsWithheld();
        snapshotItemWithheldWhenClockCannotTell();

        if (failures > 0) {
            System.err.println("WatchDeliverableTest: " + failures + " failure(s)");
            System.exit(1);
        }
        System.out.println("WatchDeliverableTest: all checks passed");
        System.exit(0);
    }
}
