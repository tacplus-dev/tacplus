// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package com.example.grid.model.chassis.memberport;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.example.grid.model.chassis.token.TokenWrapper;
import io.grpc.Status;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/**
 * The member port's in-process byte sessions (tacplus#1222): {@link
 * MemberPort#listen(InetSocketAddress, MemberPort.SessionHandler)} and {@link
 * MemberPort#open}, with no loopback socket on either side. The wire,
 * admission, rotation and expiry are the loopback forms', so these check what
 * the in-process side adds: bytes both ways across rotations, nothing handed
 * over before admission, a dropped session as an IOException, backpressure, and
 * that both forms meet on one wire. The fleet is MemberPortBehaviorTest's.
 */
class MemberPortInProcessTest {
    static final String X = MemberPortBehaviorTest.X;
    static final String Y = MemberPortBehaviorTest.Y;
    static final String SVC = MemberPortBehaviorTest.SVC;
    static final String AUD = MemberPortBehaviorTest.AUD;
    static final int MB = MemberPortBehaviorTest.MB;

    final MemberPortBehaviorTest fixture = new MemberPortBehaviorTest();

    @BeforeEach
    void setUp() throws Exception {
        fixture.setUp();
    }

    @AfterEach
    void tearDown() {
        fixture.tearDown();
    }

    /** A handler that keeps every session it is handed, in order. */
    static final class Sessions implements MemberPort.SessionHandler {
        final LinkedBlockingQueue<MemberPort.ByteSession> handed = new LinkedBlockingQueue<>();
        final AtomicInteger count = new AtomicInteger();

        @Override
        public void accept(MemberPort.ByteSession session) {
            count.incrementAndGet();
            handed.add(session);
        }

        MemberPort.ByteSession next() throws InterruptedException {
            MemberPort.ByteSession s = handed.poll(30, TimeUnit.SECONDS);
            assertTrue(s != null, "the handler was handed no session");
            return s;
        }
    }

    MemberPort member(MemberPortBehaviorTest.Minter minter) throws Exception {
        return fixture.member(minter, new AtomicReference<>(fixture.fleet.leaf(minter.namespace, SVC, "Ed25519")),
                fixture.fleet.jwks::get);
    }

    /** Writes {@code n} bytes of seed's stream in chunks of up to {@code chunk}, then shuts the output down. */
    static void send(MemberPort.ByteSession s, long seed, long n, int chunk, long pauseMillis, AtomicLong sent)
            throws IOException, InterruptedException {
        MemberportPeer.Stream stream = new MemberportPeer.Stream(seed);
        byte[] buf = new byte[chunk];
        OutputStream out = s.getOutputStream();
        while (sent.get() < n) {
            int len = (int) Math.min(n - sent.get(), chunk);
            stream.fill(buf, 0, len);
            out.write(buf, 0, len);
            sent.addAndGet(len);
            if (pauseMillis > 0) {
                Thread.sleep(pauseMillis);
            }
        }
        s.shutdownOutput();
    }

    /** Reads to EOF, checking every byte against seed's stream. */
    static MemberportPeer.Result receive(InputStream in, long seed) {
        MemberportPeer.Stream stream = new MemberportPeer.Stream(seed);
        byte[] buf = new byte[16 * 1024];
        long received = 0;
        try {
            while (true) {
                int n = in.read(buf);
                if (n < 0) {
                    return new MemberportPeer.Result(received, -1, null);
                }
                int bad = stream.check(buf, 0, n);
                if (bad >= 0) {
                    return new MemberportPeer.Result(received + n, received + bad, null);
                }
                received += n;
            }
        } catch (IOException e) {
            return new MemberportPeer.Result(received, -1, e.toString());
        }
    }

    /** Sends on a thread and receives here: one side of a full-duplex exchange. */
    static MemberportPeer.Result exchange(MemberPort.ByteSession s, long sendSeed, long n, long expectSeed,
            int chunk, long pauseMillis) throws Exception {
        CompletableFuture<Void> sending = CompletableFuture.runAsync(() -> {
            try {
                send(s, sendSeed, n, chunk, pauseMillis, new AtomicLong());
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
        MemberportPeer.Result r = receive(s.getInputStream(), expectSeed);
        sending.get(120, TimeUnit.SECONDS);
        return r;
    }

    // ==== Bytes ====

    @Test
    void bytesCrossBothWaysAcrossRotationsServedAndOpenedInProcess() throws Exception {
        // MemberPortBehaviorTest's rotation timing (#737): 6-second tokens
        // renewed with 4 seconds left, both directions trickling for about 16
        // seconds, so every cutover has bytes in flight each way.
        MemberPortBehaviorTest.Minter am = new MemberPortBehaviorTest.Minter(fixture.fleet, X, 6, 4);
        MemberPortBehaviorTest.Minter bm = new MemberPortBehaviorTest.Minter(fixture.fleet, X, 6, 4);
        MemberPort a = member(am);
        MemberPort b = member(bm);
        Sessions served = new Sessions();
        InetSocketAddress port = b.listen(MemberPortBehaviorTest.loopback0(), served);
        MemberPort.ByteSession client = fixture.track(a.open(port));
        MemberPort.ByteSession server = fixture.track(served.next());
        CompletableFuture<MemberportPeer.Result> serverSide = CompletableFuture.supplyAsync(() -> {
            try {
                return exchange(server, 21, 1_600_000, 22, 2048, 20);
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
        long start = System.currentTimeMillis();
        MemberportPeer.Result r = exchange(client, 22, 1_600_000, 21, 2048, 20);
        long elapsed = System.currentTimeMillis() - start;
        assertTrue(r.ok(1_600_000), "client: no loss, duplication or reordering: " + r
                + "; the member ports logged: " + fixture.memberPortLog());
        MemberportPeer.Result rs = serverSide.get(60, TimeUnit.SECONDS);
        assertTrue(rs.ok(1_600_000), "server: " + rs + "; the member ports logged: " + fixture.memberPortLog());
        assertTrue(elapsed > 12_500, "the session must outlive two token lifetimes, took " + elapsed + "ms");
        assertEquals(1, served.count.get(), "one byte session: the handler was handed one");
        assertTrue(am.mints.get() >= 3, "the client rotated onto new tokens: " + am.mints.get() + " mints");
    }

    @Test
    void shutdownOutputSendsFinAndThePeersFinReadsAsEof() throws Exception {
        MemberPort a = fixture.member(X);
        MemberPort b = fixture.member(X);
        Sessions served = new Sessions();
        MemberPort.ByteSession client = fixture.track(a.open(b.listen(MemberPortBehaviorTest.loopback0(), served)));
        MemberPort.ByteSession server = fixture.track(served.next());
        // The client half-closes at once; the server still sends 1 MiB after.
        client.shutdownOutput();
        assertEquals(-1, server.getInputStream().read(), "the client's fin reads as EOF");
        assertThrows(IOException.class, () -> client.getOutputStream().write(1), "no write after shutdownOutput");
        CompletableFuture<Void> pushing = CompletableFuture.runAsync(() -> {
            try {
                send(server, 5, MB, 16 * 1024, 0, new AtomicLong());
            } catch (Exception e) {
                throw new RuntimeException(e);
            }
        });
        MemberportPeer.Result r = receive(client.getInputStream(), 5);
        pushing.get(60, TimeUnit.SECONDS);
        assertTrue(r.ok(MB), "the other direction flows after a fin, then ends: " + r);
    }

    // ==== Backpressure ====

    @Test
    void aSlowReaderStallsTheWriterInsteadOfBuffering() throws Exception {
        MemberPort a = fixture.member(X);
        MemberPort b = fixture.member(X);
        Sessions served = new Sessions();
        MemberPort.ByteSession client = fixture.track(a.open(b.listen(MemberPortBehaviorTest.loopback0(), served)));
        MemberPort.ByteSession server = fixture.track(served.next());
        long total = 64L * MB;
        AtomicLong written = new AtomicLong();
        Thread writer = new Thread(() -> {
            try {
                send(client, 32, total, 64 * 1024, 0, written);
            } catch (Exception ignored) {
                // The assertion on what arrived reports it.
            }
        });
        writer.start();
        Thread.sleep(3_000);
        long buffered = written.get();
        assertTrue(buffered < 24L * MB,
                "a reader that reads nothing must stall the writer, not buffer: " + buffered + " bytes written of " + total);
        // Read now: every byte must still arrive, in order.
        MemberportPeer.Result r = receive(server.getInputStream(), 32);
        writer.join(120_000);
        assertTrue(r.ok(total), "server: " + r);
    }

    // ==== Admission ====

    @Test
    void aPeerWithoutAValidMemberTokenIsRefusedBeforeTheHandler() throws Exception {
        Sessions served = new Sessions();
        InetSocketAddress port = fixture.member(X).listen(MemberPortBehaviorTest.loopback0(), served);
        String[][] cases = {
            {"UNAUTHENTICATED", "no token", null},
            {"UNAUTHENTICATED", "garbage token", "not-a-token"},
            {"UNAUTHENTICATED", "expired token", fixture.fleet.mint(SVC, X, AUD, -10)},
            {"UNAUTHENTICATED", "gRPC audience", fixture.fleet.mint(SVC, X, SVC, 300)},
            {"PERMISSION_DENIED", "tenant Y's token", fixture.fleet.mint(SVC, Y, AUD, 300)},
            {"PERMISSION_DENIED", "another service", fixture.fleet.mint("other", X, AUD, 300)},
        };
        for (String[] c : cases) {
            MemberPortBehaviorTest.Raw r = new MemberPortBehaviorTest.Raw(fixture.rawChannel(port), c[2]);
            r.send(MemberPortBehaviorTest.open()).send(MemberPortBehaviorTest.data(new byte[] {1, 2, 3}));
            MemberPortBehaviorTest.assertRefused(Status.Code.valueOf(c[0]), r.status(5_000), c[1]);
        }
        // A member of another tenant opening in process is refused the same way.
        assertThrows(IOException.class, () -> fixture.member(Y).open(port), "tenant Y's member");
        Thread.sleep(200);
        assertEquals(0, served.count.get(), "nothing may reach the handler before admission");
    }

    @Test
    void openToAReceiverOfAnotherTenantFails() throws Exception {
        // B holds tenant X's tokens but presents a certificate naming tenant Y.
        Sessions served = new Sessions();
        MemberPort b = fixture.member(new MemberPortBehaviorTest.Minter(fixture.fleet, X, 300, 60),
                new AtomicReference<>(fixture.fleet.leaf(Y, SVC, "Ed25519")), fixture.fleet.jwks::get);
        InetSocketAddress port = b.listen(MemberPortBehaviorTest.loopback0(), served);
        assertThrows(IOException.class, () -> fixture.member(X).open(port), "refused at the handshake");
        assertEquals(0, served.count.get());
    }

    // ==== Drops ====

    /** Reads until the session fails; the IOException it failed with, or null when it ended cleanly. */
    static IOException readUntilDropped(MemberPort.ByteSession s) {
        byte[] buf = new byte[4096];
        try {
            InputStream in = s.getInputStream();
            while (in.read(buf) >= 0) {
                // Drain whatever arrived before the drop.
            }
            return null;
        } catch (IOException e) {
            return e;
        }
    }

    @Test
    void aSessionReachingItsTokensExpUnrotatedFailsTheReadWithAnIOException() throws Exception {
        MemberPortBehaviorTest.Minter stuck = new MemberPortBehaviorTest.Minter(fixture.fleet, X, 3, 1);
        MemberPort a = member(stuck);
        Sessions served = new Sessions();
        InetSocketAddress port = fixture.member(X).listen(MemberPortBehaviorTest.loopback0(), served);
        long exp = TokenWrapper.parse(stuck.token()).getExpiration() * 1000;
        stuck.neverRenew = true;
        MemberPort.ByteSession client = fixture.track(a.open(port));
        MemberPort.ByteSession server = fixture.track(served.next());
        client.getOutputStream().write(new byte[] {1, 2, 3});
        byte[] got = server.getInputStream().readNBytes(3);
        assertArrayEquals(new byte[] {1, 2, 3}, got, "the session works until exp");
        CompletableFuture<IOException> serverDrop = CompletableFuture.supplyAsync(() -> readUntilDropped(server));
        IOException e = readUntilDropped(client);
        long late = System.currentTimeMillis() - exp;
        assertTrue(e != null, "an expired, unrotated session fails the read, never a clean EOF");
        assertTrue(late > -250 && late < MemberPortStreamExpiryTest.CLOSE_BOUND_MS,
                "dropped at the token's exp: " + late + "ms after it (bound " + MemberPortStreamExpiryTest.CLOSE_BOUND_MS + "ms)");
        assertTrue(serverDrop.get(15, TimeUnit.SECONDS) != null, "the served side's read fails too");
        assertThrows(IOException.class, () -> client.getOutputStream().write(1), "and so does a write");
    }

    @Test
    void closeDropsTheSessionAndThePeersReadFails() throws Exception {
        MemberPort a = fixture.member(X);
        MemberPort b = fixture.member(X);
        Sessions served = new Sessions();
        MemberPort.ByteSession client = fixture.track(a.open(b.listen(MemberPortBehaviorTest.loopback0(), served)));
        MemberPort.ByteSession server = fixture.track(served.next());
        client.getOutputStream().write(7);
        assertEquals(7, server.getInputStream().read());
        client.close();
        assertTrue(readUntilDropped(server) != null, "the peer's read fails: a drop, not a fin");
        assertThrows(IOException.class, () -> client.getInputStream().read(), "a closed session reads nothing");

        // Closing the port drops its sessions: their next read fails.
        MemberPort.ByteSession client2 = fixture.track(a.open(b.listen(MemberPortBehaviorTest.loopback0(), served)));
        MemberPort.ByteSession server2 = fixture.track(served.next());
        CompletableFuture<IOException> clientDrop = CompletableFuture.supplyAsync(() -> readUntilDropped(client2));
        b.close();
        assertTrue(readUntilDropped(server2) != null, "the closed port's own session fails its read");
        assertTrue(clientDrop.get(15, TimeUnit.SECONDS) != null, "and so does its peer's");
        assertThrows(IOException.class, () -> a.open(new InetSocketAddress(
                java.net.InetAddress.getLoopbackAddress(), 1)), "nothing listens there");
    }

    // ==== One wire ====

    @Test
    void theInProcessAndLoopbackFormsMeetOnOneWire() throws Exception {
        MemberPort a = fixture.member(X);
        MemberPort b = fixture.member(X);
        // A loopback client (forward) to an in-process server (a handler).
        Sessions served = new Sessions();
        InetSocketAddress fwd = a.forward(b.listen(MemberPortBehaviorTest.loopback0(), served));
        try (Socket s = new Socket()) {
            s.connect(fwd, 5_000);
            CompletableFuture<MemberportPeer.Result> serverSide = CompletableFuture.supplyAsync(() -> {
                try {
                    return exchange(served.next(), 61, MB, 62, 8192, 0);
                } catch (Exception e) {
                    throw new RuntimeException(e);
                }
            });
            CompletableFuture<Void> sending = CompletableFuture.runAsync(() -> {
                try {
                    MemberportPeer.send(s, 62, MB, 8192, 0);
                } catch (Exception e) {
                    throw new RuntimeException(e);
                }
            });
            MemberportPeer.Result r = MemberportPeer.receive(s, 61, 0);
            sending.get(60, TimeUnit.SECONDS);
            assertTrue(r.ok(MB), "loopback client: " + r);
            assertTrue(serverSide.get(60, TimeUnit.SECONDS).ok(MB), "in-process server");
        }
        // An in-process client (open) to a loopback server (a target).
        MemberportPeer.Server server = fixture.push(71, MB, 72);
        MemberPort.ByteSession client = fixture.track(a.open(b.listen(MemberPortBehaviorTest.loopback0(), server.address())));
        MemberportPeer.Result r = exchange(client, 72, MB, 71, 8192, 0);
        assertTrue(r.ok(MB), "in-process client: " + r);
        MemberPortBehaviorTest.waitFor("server result", 10_000, () -> server.results.size() == 1);
        assertTrue(server.results.get(1).ok(MB), "loopback server: " + server.results.get(1));
    }
}
