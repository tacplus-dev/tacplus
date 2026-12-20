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

    // AP-21 (tacplus#1295): FromJson dropped an enum, message or well-known-type
    // element that failed to decode, and returned the rest as if whole. Each
    // valid one must survive Java's own ToJson -> FromJson, and each that cannot
    // decode must fail the whole read, singular or repeated, as a bad scalar does.
    private static void checkEnumsAndMessages() throws Exception {
        Wktprobe.WellKnownProbe valid = Wktprobe.WellKnownProbe.newBuilder()
            .setShade(Wktprobe.Shade.SHADE_LIGHT)
            .addShades(Wktprobe.Shade.SHADE_LIGHT)
            .addShades(Wktprobe.Shade.SHADE_DARK)
            .setTag(Wktprobe.Tag.newBuilder().setShade(Wktprobe.Shade.SHADE_DARK))
            .addTags(Wktprobe.Tag.newBuilder().setShade(Wktprobe.Shade.SHADE_LIGHT))
            .addTags(Wktprobe.Tag.newBuilder().setShade(Wktprobe.Shade.SHADE_DARK))
            .build();
        String own = Helpers.wellKnownProbeToJson(valid);
        Wktprobe.WellKnownProbe back = Helpers.wellKnownProbeFromJson(own);
        check(back.equals(valid), "enums and messages did not survive ToJson -> FromJson " + own + ":\n  got:  " + back);

        String[] undecodable = {
            "{\"shade\":\"PURPLE\"}",
            "{\"shades\":[\"PURPLE\"]}",
            "{\"tag\":{\"shade\":\"PURPLE\"}}",
            "{\"tags\":[{\"shade\":\"PURPLE\"}]}",
            "{\"created_at\":\"not-a-time\"}",
            "{\"seen_at\":[\"2025-12-01T00:00:00Z\",\"not-a-time\"]}",
            "{\"until_at\":\"not-a-time\"}",
            "{\"stamps\":{\"a\":\"not-a-time\"}}",
            "{\"shade\":{}}",
            "{\"shades\":[{}]}",
            "{\"tag\":5}",
            "{\"tags\":[5]}",
            "{\"shade\":99}",
            "{\"shade\":true}",
            "{\"shades\":[null]}",
            "{\"tags\":[null]}",
            "{\"stamps\":{\"a\":null}}",
            "{\"spans\":{\"a\":null}}",
            "{\"limits\":{\"a\":null}}",
            "{\"seen_at\":[null]}",
        };
        for (String json : undecodable) {
            try {
                Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson(json);
                check(false, "FromJson dropped an element that cannot decode, " + json + ", and returned " + got);
            } catch (com.gitlab.example.dummy.wkt.model.types.sys.errors.ProtoException expected) {
                // Expected: the read fails as a whole.
            }
        }

        // A google.protobuf.Value null map value is a value, NULL_VALUE, as
        // protojson reads it in Go; the entry must not be dropped.
        try {
            Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson("{\"values\":{\"a\":null,\"b\":1}}");
            check(got.getValuesCount() == 2 && got.getValuesMap().containsKey("a")
                    && got.getValuesMap().get("a").getKindCase() == com.google.protobuf.Value.KindCase.NULL_VALUE,
                "FromJson of a null Value map value did not keep it as NULL_VALUE: " + got);
        } catch (Exception e) {
            check(false, "FromJson of a null Value map value threw " + e);
        }

        // A declared value with no name (a repeated enum's zero value) is now
        // written as its proto name, and one this schema does not know as its
        // number; earlier Java
        // ToJson wrote "undefined" and Go's ToJSON "": those read back as the zero
        // value, keeping the field's length, not as a failure.
        Wktprobe.WellKnownProbe unnamed = Wktprobe.WellKnownProbe.newBuilder()
            .addShades(Wktprobe.Shade.SHADE_UNSPECIFIED)
            .addShades(Wktprobe.Shade.SHADE_DARK)
            .build();
        String light = Helpers.shadeToString(Wktprobe.Shade.SHADE_LIGHT);
        java.util.List<Wktprobe.Shade> zeroLight = java.util.List.of(Wktprobe.Shade.SHADE_UNSPECIFIED, Wktprobe.Shade.SHADE_LIGHT);
        Object[][] placeholders = {
            {Helpers.wellKnownProbeToJson(unnamed), unnamed.getShadesList()},
            {"{\"shades\":[\"\",\"" + light + "\"]}", zeroLight},
            {"{\"shades\":[\"undefined\",\"" + light + "\"]}", zeroLight},
        };
        for (Object[] c : placeholders) {
            try {
                Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson((String) c[0]);
                check(got.getShadesList().equals(c[1]), "FromJson of " + c[0] + " gave " + got);
            } catch (Exception e) {
                check(false, "FromJson of " + c[0] + " threw " + e);
            }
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

        checkEnumsAndMessages();

        // An integer wrapper in a list or a map reads from a string, as a
        // singular one does, the text held to the integer grammar (AP-21).
        try {
            Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson("{\"counts\":[\"7\",-3],\"limits\":{\"a\":\"9\",\"b\":5}}");
            check(got.getCountsCount() == 2 && got.getCounts(0).getValue() == 7 && got.getCounts(1).getValue() == -3
                    && got.getLimitsMap().get("a").getValue() == 9 && got.getLimitsMap().get("b").getValue() == 5,
                "FromJson of integer wrappers as strings in a list and a map gave " + got);
        } catch (Exception e) {
            check(false, "FromJson of integer wrappers as strings in a list and a map threw " + e);
        }
        // The other wrappers in a list, a map and a oneof read as protojson
        // reads them (JsonFormat read "true" as a BoolValue, 5 as a
        // StringValue, and a float out of range as Infinity).
        try {
            Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson("{\"amounts\":[\"1.5\",2],\"flags\":{\"a\":true,\"b\":false},\"fractions\":{\"x\":\"0.25\"},\"until_label\":\"soon\"}");
            check(got.getAmountsCount() == 2 && got.getAmounts(0).getValue() == 1.5 && got.getAmounts(1).getValue() == 2
                    && got.getFlagsMap().get("a").getValue() && !got.getFlagsMap().get("b").getValue()
                    && got.getFractionsMap().get("x").getValue() == 0.25f && got.getUntilLabel().getValue().equals("soon"),
                "FromJson of wrappers in a list, a map and a oneof gave " + got);
        } catch (Exception e) {
            check(false, "FromJson of wrappers in a list, a map and a oneof threw " + e);
        }
        for (String json : new String[] {"{\"counts\":[\"+7\"]}", "{\"counts\":[\"1e2\"]}", "{\"limits\":{\"a\":\"007\"}}", "{\"limits\":{\"a\":\"-0\"}}",
                "{\"amounts\":[\"+1\"]}", "{\"amounts\":[true]}", "{\"flags\":{\"a\":\"true\"}}", "{\"fractions\":{\"x\":\"1e39\"}}",
                "{\"fractions\":{\"x\":3.4028236e38}}", "{\"until_label\":5}"}) {
            try {
                Wktprobe.WellKnownProbe got = Helpers.wellKnownProbeFromJson(json);
                check(false, "FromJson read " + json + " as " + got);
            } catch (com.gitlab.example.dummy.wkt.model.types.sys.errors.ProtoException expected) {
                // Expected.
            }
        }

        if (failures > 0) {
            System.err.println("WellKnownJsonTest: " + failures + " check(s) failed");
            System.exit(1);
        }
        System.out.println("WellKnownJsonTest: all checks passed");
    }
}
