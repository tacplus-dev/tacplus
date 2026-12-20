// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Gate self-test for the shared JSON decoding fixture (AP-21, tacplus#1295).
// NOT generated: run.sh copies this file into the generated common2/user types
// package before the Java compile and runs it as a main-method self-test, with
// the path of json_decode_cases.json as its argument.
//
// What it pins: Helpers.decodeProbeFromJson accepts and refuses every input of
// json_decode_cases.json as Go's and Rust's generated decoders do, and toJson
// writes the zero value as its proto name and an undeclared value as its
// number, never the "undefined" placeholder. Numbers are compared exactly
// (same), not through a double as Gson's JsonPrimitive.equals compares a
// parsed number.

package com.gitlab.example.dummy.proto.model.types.common2.user;

import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;

public class JsonDecodeTest {
    private static int failures = 0;

    private static void check(boolean ok, String what) {
        if (!ok) {
            failures++;
            System.err.println("FAIL: " + what);
        }
    }

    // same compares two JSON values, each number by its exact decimal value.
    private static boolean same(JsonElement a, JsonElement b) {
        if (a.isJsonPrimitive() && b.isJsonPrimitive()
            && a.getAsJsonPrimitive().isNumber() && b.getAsJsonPrimitive().isNumber()) {
            return new java.math.BigDecimal(a.getAsString()).compareTo(new java.math.BigDecimal(b.getAsString())) == 0;
        }
        if (a.isJsonObject() && b.isJsonObject()) {
            JsonObject x = a.getAsJsonObject();
            JsonObject y = b.getAsJsonObject();
            if (!x.keySet().equals(y.keySet())) {
                return false;
            }
            for (String k : x.keySet()) {
                if (!same(x.get(k), y.get(k))) {
                    return false;
                }
            }
            return true;
        }
        if (a.isJsonArray() && b.isJsonArray()) {
            JsonArray x = a.getAsJsonArray();
            JsonArray y = b.getAsJsonArray();
            if (x.size() != y.size()) {
                return false;
            }
            for (int i = 0; i < x.size(); i++) {
                if (!same(x.get(i), y.get(i))) {
                    return false;
                }
            }
            return true;
        }
        return a.equals(b);
    }

    // fl is a float as the view states it: a number, or for NaN and the
    // infinities the string proto3 JSON writes. A float is widened exactly, and
    // compared by its shortest decimal, as Go and Rust print it.
    private static JsonElement fl(double f) {
        if (Double.isNaN(f)) {
            return new com.google.gson.JsonPrimitive("NaN");
        }
        if (Double.isInfinite(f)) {
            return new com.google.gson.JsonPrimitive(f > 0 ? "Infinity" : "-Infinity");
        }
        return new com.google.gson.JsonPrimitive(java.math.BigDecimal.valueOf(f));
    }

    // bytes is bytes as the view states them: a list of numbers.
    private static JsonArray bytes(com.google.protobuf.ByteString b) {
        JsonArray a = new JsonArray();
        for (byte x : b.toByteArray()) {
            a.add(x & 0xff);
        }
        return a;
    }

    // input is the case's input: its raw text when it has one (a spelling the
    // case file's own JSON cannot keep, such as a duplicate key), else its json.
    private static String input(JsonObject c) {
        return c.has("text") ? c.get("text").getAsString() : c.get("json").toString();
    }

    // The language-neutral view json_decode_cases.json states.
    private static JsonObject view(User.DecodeProbe p) {
        JsonObject v = new JsonObject();
        if (p.getShadeValue() != 0) {
            v.addProperty("shade", p.getShadeValue());
        }
        if (p.getShadesCount() > 0) {
            JsonArray a = new JsonArray();
            p.getShadesValueList().forEach(a::add);
            v.add("shades", a);
        }
        if (p.hasTag()) {
            v.addProperty("tag", p.getTag().getShadeValue());
        }
        if (p.getTagsCount() > 0) {
            JsonArray a = new JsonArray();
            p.getTagsList().forEach(t -> a.add(t.getShadeValue()));
            v.add("tags", a);
        }
        if (p.getTagMapCount() > 0) {
            JsonObject m = new JsonObject();
            for (Map.Entry<String, User.DecodeTag> e : p.getTagMapMap().entrySet()) {
                m.addProperty(e.getKey(), e.getValue().getShadeValue());
            }
            v.add("tag_map", m);
        }
        if (p.hasPickedTag()) {
            v.addProperty("picked_tag", p.getPickedTag().getShadeValue());
        }
        if (p.hasPickedCount()) {
            v.addProperty("picked_count", p.getPickedCount());
        }
        if (p.hasPickedOn()) {
            v.addProperty("picked_on", p.getPickedOn());
        }
        if (p.getLabelsCount() > 0) {
            JsonArray a = new JsonArray();
            p.getLabelsList().forEach(a::add);
            v.add("labels", a);
        }
        if (p.getCountsCount() > 0) {
            JsonObject m = new JsonObject();
            p.getCountsMap().forEach((k, c) -> m.addProperty(String.valueOf(k), c));
            v.add("counts", m);
        }
        if (p.getCount() != 0) {
            v.addProperty("count", p.getCount());
        }
        if (p.getShadeMapCount() > 0) {
            JsonObject m = new JsonObject();
            p.getShadeMapValueMap().forEach(m::addProperty);
            v.add("shade_map", m);
        }
        if (!p.getNote().isEmpty()) {
            v.addProperty("note", p.getNote());
        }
        if (p.getSize() != 0) {
            v.addProperty("size", Integer.toUnsignedLong(p.getSize()));
        }
        if (p.getBig() != 0) {
            v.addProperty("big", new java.math.BigInteger(Long.toUnsignedString(p.getBig())));
        }
        if (p.getOn()) {
            v.addProperty("on", true);
        }
        if (!p.getBlob().isEmpty()) {
            v.add("blob", bytes(p.getBlob()));
        }
        if (p.getRatio() != 0) {
            v.add("ratio", fl(p.getRatio()));
        }
        if (p.hasMaybe()) {
            v.addProperty("maybe", p.getMaybe());
        }
        if (p.getShadeByFlagCount() > 0) {
            JsonObject m = new JsonObject();
            p.getShadeByFlagValueMap().forEach((k, s) -> m.addProperty(String.valueOf(k), s));
            v.add("shade_by_flag", m);
        }
        if (p.getWeight() != 0) {
            v.add("weight", fl(p.getWeight()));
        }
        if (p.getSmall() != 0) {
            v.addProperty("small", p.getSmall());
        }
        if (p.getZig32() != 0) {
            v.addProperty("zig32", p.getZig32());
        }
        if (p.getZig64() != 0) {
            v.addProperty("zig64", p.getZig64());
        }
        if (p.getFix32() != 0) {
            v.addProperty("fix32", Integer.toUnsignedLong(p.getFix32()));
        }
        if (p.getFix64() != 0) {
            v.addProperty("fix64", new java.math.BigInteger(Long.toUnsignedString(p.getFix64())));
        }
        if (p.getSfix32() != 0) {
            v.addProperty("sfix32", p.getSfix32());
        }
        if (p.getSfix64() != 0) {
            v.addProperty("sfix64", p.getSfix64());
        }
        if (p.getRepInt32Count() > 0) {
            JsonArray a = new JsonArray();
            p.getRepInt32List().forEach(a::add);
            v.add("rep_int32", a);
        }
        if (p.getRepInt64Count() > 0) {
            JsonArray a = new JsonArray();
            p.getRepInt64List().forEach(a::add);
            v.add("rep_int64", a);
        }
        if (p.getRepUint32Count() > 0) {
            JsonArray a = new JsonArray();
            p.getRepUint32List().forEach(x -> a.add(Integer.toUnsignedLong(x)));
            v.add("rep_uint32", a);
        }
        if (p.getRepUint64Count() > 0) {
            JsonArray a = new JsonArray();
            p.getRepUint64List().forEach(x -> a.add(new java.math.BigInteger(Long.toUnsignedString(x))));
            v.add("rep_uint64", a);
        }
        if (p.getRepFloatCount() > 0) {
            JsonArray a = new JsonArray();
            p.getRepFloatList().forEach(x -> a.add(fl(x)));
            v.add("rep_float", a);
        }
        if (p.getRepDoubleCount() > 0) {
            JsonArray a = new JsonArray();
            p.getRepDoubleList().forEach(x -> a.add(fl(x)));
            v.add("rep_double", a);
        }
        if (p.getRepBoolCount() > 0) {
            JsonArray a = new JsonArray();
            p.getRepBoolList().forEach(a::add);
            v.add("rep_bool", a);
        }
        if (p.getRepBytesCount() > 0) {
            JsonArray a = new JsonArray();
            p.getRepBytesList().forEach(x -> a.add(bytes(x)));
            v.add("rep_bytes", a);
        }
        if (p.getByInt64Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByInt64Map().forEach((k, x) -> m.addProperty(String.valueOf(k), x));
            v.add("by_int64", m);
        }
        if (p.getByUint32Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByUint32Map().forEach((k, x) -> m.addProperty(Integer.toUnsignedString(k), x));
            v.add("by_uint32", m);
        }
        if (p.getByUint64Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByUint64Map().forEach((k, x) -> m.add(Long.toUnsignedString(k), fl(x)));
            v.add("by_uint64", m);
        }
        if (p.getByBoolCount() > 0) {
            JsonObject m = new JsonObject();
            p.getByBoolMap().forEach((k, x) -> m.addProperty(String.valueOf(k), x));
            v.add("by_bool", m);
        }
        if (p.getByFix32Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByFix32Map().forEach((k, x) -> m.addProperty(Integer.toUnsignedString(k), x));
            v.add("by_fix32", m);
        }
        if (p.getByFix64Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByFix64Map().forEach((k, x) -> m.addProperty(Long.toUnsignedString(k), new java.math.BigInteger(Long.toUnsignedString(x))));
            v.add("by_fix64", m);
        }
        if (p.getByZig32Count() > 0) {
            JsonObject m = new JsonObject();
            p.getByZig32Map().forEach((k, x) -> m.add(String.valueOf(k), fl(x)));
            v.add("by_zig32", m);
        }
        if (p.getByNameCount() > 0) {
            JsonObject m = new JsonObject();
            p.getByNameMap().forEach((k, x) -> m.add(k, bytes(x)));
            v.add("by_name", m);
        }
        if (p.getNotesCount() > 0) {
            JsonObject m = new JsonObject();
            p.getNotesMap().forEach(m::addProperty);
            v.add("notes", m);
        }
        if (!p.getKeyedNote().isEmpty()) {
            v.addProperty("keyed_note", p.getKeyedNote());
        }
        if (!p.getAliasNote().isEmpty()) {
            v.addProperty("alias_note", p.getAliasNote());
        }
        if (p.hasMaybeNote()) {
            v.addProperty("maybe_note", p.getMaybeNote());
        }
        if (p.hasMaybeOn()) {
            v.addProperty("maybe_on", p.getMaybeOn());
        }
        if (p.hasMaybeWeight()) {
            v.add("maybe_weight", fl(p.getMaybeWeight()));
        }
        if (p.hasMaybeShade()) {
            v.addProperty("maybe_shade", p.getMaybeShadeValue());
        }
        if (p.hasPickedNote()) {
            v.addProperty("picked_note", p.getPickedNote());
        }
        if (p.hasPickedWeight()) {
            v.add("picked_weight", fl(p.getPickedWeight()));
        }
        if (p.hasPickedBlob()) {
            v.add("picked_blob", bytes(p.getPickedBlob()));
        }
        if (p.hasAt()) {
            JsonArray a = new JsonArray();
            a.add(p.getAt().getSeconds());
            a.add(p.getAt().getNanos());
            v.add("at", a);
        }
        if (p.hasSpan()) {
            JsonArray a = new JsonArray();
            a.add(p.getSpan().getSeconds());
            a.add(p.getSpan().getNanos());
            v.add("span", a);
        }
        if (p.hasLimit()) {
            v.addProperty("limit", p.getLimit().getValue());
        }
        if (p.getAliasCount() != 0) {
            v.addProperty("alias_count", p.getAliasCount());
        }
        if (p.getAliasRatio() != 0) {
            v.add("alias_ratio", fl(p.getAliasRatio()));
        }
        if (p.hasAliasKeyed()) {
            JsonObject k = new JsonObject();
            if (p.getAliasKeyed().getByIdCount() > 0) {
                JsonObject m = new JsonObject();
                p.getAliasKeyed().getByIdMap().forEach((id, x) -> m.addProperty(String.valueOf(id), x));
                k.add("by_id", m);
            }
            if (p.getAliasKeyed().getN() != 0) {
                k.addProperty("n", p.getAliasKeyed().getN());
            }
            if (!p.getAliasKeyed().getData().isEmpty()) {
                k.add("data", bytes(p.getAliasKeyed().getData()));
            }
            v.add("alias_keyed", k);
        }
        if (p.hasFlagValue()) {
            v.addProperty("flag_value", p.getFlagValue().getValue());
        }
        if (p.hasTextValue()) {
            v.addProperty("text_value", p.getTextValue().getValue());
        }
        if (p.hasAmountValue()) {
            v.add("amount_value", fl(p.getAmountValue().getValue()));
        }
        if (p.hasFractionValue()) {
            v.add("fraction_value", fl(p.getFractionValue().getValue()));
        }
        if (p.hasExtra()) {
            try {
                v.add("extra", JsonParser.parseString(com.google.protobuf.util.JsonFormat.printer().print(p.getExtra())));
            } catch (com.google.protobuf.InvalidProtocolBufferException ex) {
                throw new IllegalStateException(ex);
            }
        }
        return v;
    }

    public static void main(String[] args) throws Exception {
        JsonObject cases = JsonParser.parseString(Files.readString(Path.of(args[0]))).getAsJsonObject();
        JsonArray accept = cases.getAsJsonArray("accept");
        JsonArray reject = cases.getAsJsonArray("reject");
        check(accept.size() > 0 && reject.size() > 0, "json_decode_cases.json holds no cases");
        for (JsonElement e : accept) {
            JsonObject c = e.getAsJsonObject();
            String json = input(c);
            try {
                JsonObject got = view(Helpers.decodeProbeFromJson(json));
                check(same(got, c.get("want")),
                    "accept " + c.get("name") + ": " + json + " gave " + got + ", want " + c.get("want"));
            } catch (Exception ex) {
                check(false, "accept " + c.get("name") + ": " + json + " failed: " + ex);
            }
        }
        for (JsonElement e : reject) {
            JsonObject c = e.getAsJsonObject();
            String json = input(c);
            try {
                User.DecodeProbe got = Helpers.decodeProbeFromJson(json);
                check(false, "reject " + c.get("name") + ": " + json + " was read as " + view(got));
            } catch (com.gitlab.example.dummy.proto.model.types.sys.errors.ProtoException expected) {
                // Expected: the read fails as a whole.
            } catch (Exception other) {
                check(false, "reject " + c.get("name") + ": " + json + " threw " + other + ", not a ProtoException");
            }
        }

        // A quoted integer of a million digits is refused, and quickly:
        // BigDecimal's parse of one costs the square of its length (about 20 s
        // here). The bound is loose; a bounded read takes milliseconds.
        String digits = "1" + "0".repeat(999999);
        for (String field : new String[] {"count", "size", "big", "small", "limit", "alias_count"}) {
            long start = System.nanoTime();
            try {
                Helpers.decodeProbeFromJson("{\"" + field + "\":\"" + digits + "\"}");
                check(false, field + ": a million-digit integer was read");
            } catch (com.gitlab.example.dummy.proto.model.types.sys.errors.ProtoException expected) {
                // Expected.
            }
            long ms = (System.nanoTime() - start) / 1_000_000;
            check(ms < 2000, field + ": refusing a million-digit integer took " + ms + " ms");
        }
        // A float's text is read in time linear in its length too.
        for (String field : new String[] {"ratio", "weight", "amount_value", "fraction_value"}) {
            long start = System.nanoTime();
            try {
                Helpers.decodeProbeFromJson("{\"" + field + "\":\"0." + digits + "\"}");
            } catch (Exception ex) {
                check(false, field + ": a million-digit fraction failed: " + ex);
            }
            long ms = (System.nanoTime() - start) / 1_000_000;
            check(ms < 2000, field + ": reading a million-digit fraction took " + ms + " ms");
        }
        {
            long start = System.nanoTime();
            try {
                Helpers.decodeProbeFromJson("{\"by_int64\":{\"" + digits + "\":\"a\"}}");
                check(false, "by_int64: a million-digit key was read");
            } catch (com.gitlab.example.dummy.proto.model.types.sys.errors.ProtoException expected) {
                // Expected.
            }
            long ms = (System.nanoTime() - start) / 1_000_000;
            check(ms < 2000, "by_int64: refusing a million-digit key took " + ms + " ms");
        }

        // NaN and the infinities read in a FloatValue and a DoubleValue, as
        // protojson reads and writes them; Rust refuses them (a documented
        // deviation).
        try {
            User.DecodeProbe got = Helpers.decodeProbeFromJson("{\"amount_value\":\"NaN\",\"fraction_value\":\"-Infinity\"}");
            check(Double.isNaN(got.getAmountValue().getValue()) && got.getFractionValue().getValue() == Float.NEGATIVE_INFINITY,
                "NaN and -Infinity in float wrappers read as " + got);
        } catch (Exception ex) {
            check(false, "NaN and -Infinity in float wrappers failed: " + ex);
        }

        // A float32 JSON number whose nearest double is a float32 midpoint, but
        // which is above it, rounds up once, as its string form does in all
        // three languages; Rust rounds it twice (a documented deviation).
        {
            float ratio = Helpers.decodeProbeFromJson("{\"ratio\":1.00000005960464477539062500000000001}").getRatio();
            check(ratio == 1.0000001192092896f, "a float32 number above a midpoint read as " + ratio);
            float fraction = Helpers.decodeProbeFromJson("{\"fraction_value\":1.00000005960464477539062500000000001}").getFractionValue().getValue();
            check(fraction == 1.0000001192092896f, "a FloatValue number above a midpoint read as " + fraction);
        }

        User.DecodeProbe msg = User.DecodeProbe.newBuilder()
            .setShade(User.DecodeShade.DECODE_SHADE_DARK)
            .addShades(User.DecodeShade.DECODE_SHADE_UNDEFINED)
            .addShades(User.DecodeShade.DECODE_SHADE_DARK)
            .setTag(User.DecodeTag.newBuilder())
            .addTags(User.DecodeTag.newBuilder())
            .addTags(User.DecodeTag.newBuilder().setShade(User.DecodeShade.DECODE_SHADE_LIGHT))
            .putTagMap("a", User.DecodeTag.getDefaultInstance())
            .setPickedTag(User.DecodeTag.newBuilder().setShade(User.DecodeShade.DECODE_SHADE_LIGHT))
            .putShadeMap("z", User.DecodeShade.DECODE_SHADE_UNDEFINED)
            .putShadeMap("d", User.DecodeShade.DECODE_SHADE_DARK)
            .setSize(-1)
            .setBig(-1L)
            .setOn(true)
            .setBlob(com.google.protobuf.ByteString.copyFromUtf8("hi"))
            .setRatio(-0.25f)
            .setMaybe(0)
            .putShadeByFlag(true, User.DecodeShade.DECODE_SHADE_DARK)
            .putShadeByFlag(false, User.DecodeShade.DECODE_SHADE_UNDEFINED)
            .putByUint32(-1, true)
            .putByUint64(-1L, 0.5)
            .putByFix32(-1, 7L)
            .putByFix64(-1L, -1L)
            .build();
        String out = Helpers.decodeProbeToJson(msg);
        check(out.contains("\"shades\":[\"DECODE_SHADE_UNDEFINED\",\"dark\"]"), "toJson did not write the zero value as its proto name beside a name: " + out);
        check(out.contains("\"shade_map\":{\"z\":\"DECODE_SHADE_UNDEFINED\",\"d\":\"dark\"}"), "toJson did not write enum map values as names, the zero value's as its proto name: " + out);
        check(out.contains("\"size\":4294967295,\"big\":18446744073709551615"), "toJson did not write uint32 and uint64 as their unsigned values: " + out);
        try {
            JsonObject back = view(Helpers.decodeProbeFromJson(out));
            JsonElement want = JsonParser.parseString(
                "{\"shade\":2,\"shades\":[0,2],\"tag\":0,\"tags\":[0,1],\"tag_map\":{\"a\":0},\"picked_tag\":1,"
                + "\"shade_map\":{\"z\":0,\"d\":2},\"size\":4294967295,\"big\":18446744073709551615,"
                + "\"on\":true,\"blob\":[104,105],\"ratio\":-0.25,\"maybe\":0,\"shade_by_flag\":{\"true\":2,\"false\":0},"
                + "\"by_uint32\":{\"4294967295\":true},\"by_uint64\":{\"18446744073709551615\":0.5},"
                + "\"by_fix32\":{\"4294967295\":7},\"by_fix64\":{\"18446744073709551615\":18446744073709551615}}");
            check(same(back, want), "toJson -> fromJson gave " + back + ", want " + want + " (via " + out + ")");
        } catch (Exception ex) {
            check(false, "fromJson of toJson's own " + out + " failed: " + ex);
        }

        // A value this schema does not declare is written as its number, so it
        // survives a reader that knows it; this schema's reader refuses it.
        String unknown = Helpers.decodeProbeToJson(User.DecodeProbe.newBuilder().setShadeValue(7).addShadesValue(7).putShadeMapValue("u", 7).build());
        check(unknown.equals("{\"shade\":7,\"shades\":[7],\"shade_map\":{\"u\":7}}"), "toJson of an undeclared value: " + unknown + ", want its number");
        try {
            Helpers.decodeProbeFromJson(unknown);
            check(false, "fromJson read the undeclared value of " + unknown);
        } catch (com.gitlab.example.dummy.proto.model.types.sys.errors.ProtoException expected) {
            // Expected.
        }

        // A oneof scalar is written when it is the member set, at zero too.
        String counted = Helpers.decodeProbeToJson(User.DecodeProbe.newBuilder().setPickedCount(0).build());
        check(counted.equals("{\"picked_count\":0}"), "toJson of a oneof scalar at zero: " + counted);
        try {
            check(Helpers.decodeProbeFromJson(counted).hasPickedCount(), "toJson -> fromJson of " + counted + " lost the oneof scalar");
        } catch (Exception ex) {
            check(false, "fromJson of toJson's own " + counted + " failed: " + ex);
        }

        if (failures > 0) {
            System.err.println("JsonDecodeTest: " + failures + " check(s) failed");
            System.exit(1);
        }
        System.out.println("JsonDecodeTest: all checks passed");
    }
}
