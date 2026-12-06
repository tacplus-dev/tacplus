// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// The java leg of the trace-token gate (issue #265): the generated
// TraceTokens.verify against cross-test/fixtures/trace_token_vectors.json.
// Mirrors the go leg (trace_token_test.go).

package tracetoken;

import com.gitlab.example.tacplus.tracetoken.tracetokenclient.model.chassis.jwk.ImmutableJwk;
import com.gitlab.example.tacplus.tracetoken.tracetokenclient.model.chassis.token.TraceTokens;
import com.gitlab.example.tacplus.tracetoken.tracetokenclient.model.types.sys.jwk.JwkOuterClass;
import com.gitlab.example.tacplus.tracetoken.tracetokenclient.model.types.sys.key.KeyOuterClass;
import com.gitlab.example.tacplus.tracetoken.tracetokenclient.model.types.sys.trace.Trace.TraceTokenClaims;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

public final class TraceTokenTest {

    private TraceTokenTest() {}

    private static String str(JsonObject m, String k) {
        JsonElement v = m.get(k);
        return v != null && v.isJsonPrimitive() && v.getAsJsonPrimitive().isString() ? v.getAsString() : "";
    }

    private static ImmutableJwk jwk(JsonObject m) throws Exception {
        KeyOuterClass.KeyType kty = switch (str(m, "kty")) {
            case "RSA" -> KeyOuterClass.KeyType.KEY_TYPE_RSA;
            case "EC" -> KeyOuterClass.KeyType.KEY_TYPE_EC;
            case "OKP" -> KeyOuterClass.KeyType.KEY_TYPE_OKP;
            default -> KeyOuterClass.KeyType.KEY_TYPE_UNDEFINED;
        };
        return ImmutableJwk.from(JwkOuterClass.Jwk.newBuilder()
                .setKty(kty)
                .setKid(str(m, "kid"))
                .setN(str(m, "n"))
                .setE(str(m, "e"))
                .setCrv(str(m, "crv"))
                .setX(str(m, "x"))
                .setY(str(m, "y"))
                .build());
    }

    public static void main(String[] args) throws Exception {
        if (args.length != 1) {
            System.err.println("usage: TraceTokenTest <fixture.json>");
            System.exit(2);
        }
        JsonObject root;
        try {
            root = JsonParser.parseString(Files.readString(Path.of(args[0]), StandardCharsets.UTF_8)).getAsJsonObject();
        } catch (IOException e) {
            throw new IllegalStateException("read fixture", e);
        }
        Map<String, ImmutableJwk> keys = new HashMap<>();
        for (JsonElement e : root.getAsJsonArray("jwks")) {
            JsonObject m = e.getAsJsonObject();
            keys.put(str(m, "kid"), jwk(m));
        }
        long now = root.get("now").getAsLong();

        List<String> failures = new ArrayList<>();
        int total = 0;
        int accepted = 0;
        for (JsonElement e : root.getAsJsonArray("cases")) {
            JsonObject c = e.getAsJsonObject();
            total++;
            String name = str(c, "name");
            String expect = str(c, "expect");
            String token = str(c, "token");
            TraceTokenClaims got = null;
            String err = null;
            try {
                got = TraceTokens.verify(token, keys::get, now);
            } catch (TraceTokens.InvalidTraceTokenException ex) {
                err = ex.getMessage();
            }
            if ("accept".equals(expect)) {
                if (err != null) {
                    failures.add(name + ": expected accept, got " + err);
                    continue;
                }
                JsonObject w = c.getAsJsonObject("claims");
                if (!got.getId().equals(str(w, "trace_id")) || !got.getScope().equals(str(w, "scope"))
                        || !got.getRequester().equals(str(w, "requester"))
                        || got.getIat() != w.get("iat").getAsLong() || got.getExp() != w.get("exp").getAsLong()) {
                    failures.add(name + ": claims " + got + ", want " + w);
                }
                accepted++;
                continue;
            }
            if (err == null) {
                failures.add(name + ": expected " + expect + ", but the token verified");
                continue;
            }
            if (!err.contains("trace token: " + expect)) {
                failures.add(name + ": error \"" + err + "\" does not name \"" + expect + "\"");
            }
            if (!token.isEmpty() && err.contains(token)) {
                failures.add(name + ": error echoes the token");
            }
        }
        int callers = 0;
        for (JsonElement e : root.getAsJsonArray("callers")) {
            JsonObject c = e.getAsJsonObject();
            callers++;
            String[] got = TraceTokens.caller("Bearer " + str(c, "token"));
            if (!got[0].equals(str(c, "tid")) || !got[1].equals(str(c, "peer"))) {
                failures.add("caller " + str(c, "name") + ": caller() = (" + got[0] + ", " + got[1] + "), want ("
                        + str(c, "tid") + ", " + str(c, "peer") + ")");
            }
        }
        String[] none = TraceTokens.caller(null);
        if (!none[0].isEmpty() || !none[1].isEmpty()) {
            failures.add("no header: caller() is not empty");
        }
        for (String f : failures) {
            System.out.println("FAIL: " + f);
        }
        System.out.println("trace-token java: " + total + " cases, " + accepted + " accepted, " + callers + " callers");
        if (!failures.isEmpty()) {
            System.exit(1);
        }
    }
}
