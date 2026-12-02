// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the well-known-type fixture's (cross-test/proto-wkt) JSON
// helpers. NOT generated: run.sh copies this file into the generated
// wkt/wktprobe types package before the Java compile and runs it as a
// main-method self-test.
//
// What it pins (tacplus#1060): proto3 JSON writes a Timestamp and a Duration as
// strings and a wrapper as a bare scalar, and Java's ToJson writes them that
// way (JsonFormat.printer()). FromJson read a well-known type only from a JSON
// object, so it dropped every one of them: a Java kernel lost
// Tenant.created_at on each restart. wktprobe.WellKnownProbe carries a
// Timestamp, a Duration and two wrappers, singular, repeated, in a oneof and
// as a map value. Each must survive Java's own ToJson -> FromJson, and come
// out of FromJson of the same message as Go (protojson, the proto field
// names) and Rust (pbjson, the lowerCamel names) write it.

package com.gitlab.example.dummy.wkt.model.types.wkt.wktprobe;

import com.google.protobuf.Duration;
import com.google.protobuf.Int64Value;
import com.google.protobuf.StringValue;
import com.google.protobuf.Timestamp;

public class WellKnownJsonTest {
    private static int failures = 0;

    private static void check(boolean ok, String what) {
        if (!ok) {
            failures++;
            System.err.println("FAIL: " + what);
        }
    }

    private static Timestamp ts(long seconds, int nanos) {
        return Timestamp.newBuilder().setSeconds(seconds).setNanos(nanos).build();
    }

    private static Duration dur(long seconds, int nanos) {
        return Duration.newBuilder().setSeconds(seconds).setNanos(nanos).build();
    }

    // 2025-12-01T00:00:00Z, 2025-12-02T12:30:00.250Z, 2026-01-01T00:00:00Z
    private static final long DEC_1 = 1764547200L;
    private static final long DEC_2_1230 = 1764678600L;
    private static final long JAN_1 = 1767225600L;

    private static Wktprobe.WellKnownProbe expected() {
        return Wktprobe.WellKnownProbe.newBuilder()
            .setCreatedAt(ts(DEC_1, 0))
            .setTtl(dur(1, 500_000_000))
            .setLimit(Int64Value.of(42))
            .setLabel(StringValue.of("acme"))
            .addSeenAt(ts(DEC_1, 0))
            .addSeenAt(ts(DEC_2_1230, 250_000_000))
            .addWindows(dur(1, 0))
            .addWindows(dur(0, 250_000_000))
            .addCounts(Int64Value.of(1))
            .addCounts(Int64Value.of(-2))
            .setUntilAt(ts(JAN_1, 0))
            .putStamps("a", ts(DEC_1, 0))
            .build();
    }

    // The message as Go's protojson writes it (UseProtoNames, as the generated
    // Go ToJSON): proto field names, an Int64Value as a string.
    private static final String GO_JSON = "{"
        + "\"created_at\":\"2025-12-01T00:00:00Z\","
        + "\"ttl\":\"1.500s\","
        + "\"limit\":\"42\","
        + "\"label\":\"acme\","
        + "\"seen_at\":[\"2025-12-01T00:00:00Z\",\"2025-12-02T12:30:00.250Z\"],"
        + "\"windows\":[\"1s\",\"0.250s\"],"
        + "\"counts\":[\"1\",\"-2\"],"
        + "\"until_at\":\"2026-01-01T00:00:00Z\","
        + "\"stamps\":{\"a\":\"2025-12-01T00:00:00Z\"}"
        + "}";

    // The message as Rust's pbjson writes it: lowerCamel names, a Duration with
    // its fraction trimmed, an Int64Value as a string. A wrapper is also read
    // from a bare JSON number, which proto3 JSON accepts for a 64-bit integer.
    private static final String RUST_JSON = "{"
        + "\"createdAt\":\"2025-12-01T00:00:00Z\","
        + "\"ttl\":\"1.5s\","
        + "\"limit\":42,"
        + "\"label\":\"acme\","
        + "\"seenAt\":[\"2025-12-01T00:00:00Z\",\"2025-12-02T12:30:00.250Z\"],"
        + "\"windows\":[\"1s\",\"0.25s\"],"
        + "\"counts\":[\"1\",-2],"
        + "\"untilAt\":\"2026-01-01T00:00:00Z\","
        + "\"stamps\":{\"a\":\"2025-12-01T00:00:00Z\"}"
        + "}";

    private static void checkRead(String what, String json) {
        try {
            Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson(json);
            Wktprobe.WellKnownProbe want = expected();
            check(got.equals(want), what + ": FromJson lost or changed a well-known-type field:\n  got:  " + got + "\n  want: " + want);
        } catch (Exception e) {
            check(false, what + ": FromJson threw " + e);
        }
    }

    public static void main(String[] args) throws Exception {
        String own = Helpers.wellKnownProbeToJson(expected());
        check(own.contains("\"created_at\":\"2025-12-01T00:00:00Z\""), "ToJson does not write created_at as an RFC 3339 string: " + own);
        checkRead("Java's own ToJson " + own, own);
        checkRead("Go's protojson", GO_JSON);
        checkRead("Rust's pbjson", RUST_JSON);

        Wktprobe.WellKnownProbe after = Helpers.wellKnownProbeFromJson("{\"until_after\":\"30s\"}");
        check(after.getUntilCase() == Wktprobe.WellKnownProbe.UntilCase.UNTIL_AFTER && after.getUntilAfter().equals(dur(30, 0)),
            "FromJson lost the oneof's Duration member: " + after);

        if (failures > 0) {
            System.err.println("WellKnownJsonTest: " + failures + " check(s) failed");
            System.exit(1);
        }
        System.out.println("WellKnownJsonTest: all checks passed");
    }
}
