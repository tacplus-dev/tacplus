// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// The java leg of the trace-id gate (issue #265): every value of
// cross-test/fixtures/trace_id_vectors.json set on the trace_id of a generated
// message (the request and the response), checked by the GENERATED validation.
// An ok case validates; any other is refused with text naming trace_id and the
// case's reason, never echoing the value.

package traceid;

import com.gitlab.example.tacplus.traceid.traceidclient.model.types.sys.errors.ProtoException;
import com.gitlab.example.tacplus.traceid.traceidclient.model.types.traceid.traceidclient.Helpers;
import com.gitlab.example.tacplus.traceid.traceidclient.model.types.traceid.traceidclient.Traceidclient;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

public final class TraceIdTest {

    private TraceIdTest() {}

    @FunctionalInterface
    interface Check {
        void run() throws ProtoException;
    }

    // outcome is "ok" when the check passes, else the refusal's text.
    private static String outcome(Check check) {
        try {
            check.run();
            return "ok";
        } catch (ProtoException e) {
            return String.valueOf(e.getMessage());
        }
    }

    // verdict is null when got matches expect, else what is wrong.
    private static String verdict(String got, String expect, String value) {
        if ("ok".equals(expect)) {
            return "ok".equals(got) ? null : "expected ok, got " + got;
        }
        if ("ok".equals(got)) {
            return "expected " + expect + ", but it validated";
        }
        if (!got.contains("trace_id") || !got.contains(expect)) {
            return "expected a refusal naming trace_id and \"" + expect + "\", got " + got;
        }
        if (!value.isEmpty() && got.contains(value)) {
            return "the refusal echoes the value: " + got;
        }
        return null;
    }

    public static void main(String[] args) throws IOException {
        if (args.length != 1) {
            System.err.println("usage: TraceIdTest <fixture.json>");
            System.exit(2);
        }
        JsonObject root = JsonParser.parseString(
                Files.readString(Path.of(args[0]), StandardCharsets.UTF_8)).getAsJsonObject();

        List<String> failures = new ArrayList<>();
        int total = 0;
        int accepted = 0;
        for (JsonElement e : root.getAsJsonArray("cases")) {
            JsonObject c = e.getAsJsonObject();
            total++;
            String name = c.get("name").getAsString();
            String value = c.get("value").getAsString();
            String expect = c.get("expect").getAsString();
            switch (expect) {
                case "ok", "wrong length", "invalid character", "low entropy" -> { }
                default -> {
                    failures.add(name + ": unknown expect " + expect);
                    continue;
                }
            }
            Traceidclient.TraceIdRequest req = Traceidclient.TraceIdRequest.newBuilder()
                    .setName("n").setTraceId(value).build();
            Traceidclient.TraceIdResponse resp = Traceidclient.TraceIdResponse.newBuilder()
                    .setName("n").setTraceId(value).build();
            String reqWrong = verdict(outcome(() -> Helpers.validateTraceIdRequest(req)), expect, value);
            String respWrong = verdict(outcome(() -> Helpers.validateTraceIdResponse(resp)), expect, value);
            if (reqWrong != null) {
                failures.add(name + " (TraceIdRequest): " + reqWrong);
            }
            if (respWrong != null) {
                failures.add(name + " (TraceIdResponse): " + respWrong);
            }
            if (reqWrong == null && respWrong == null && "ok".equals(expect)) {
                accepted++;
            }
        }

        for (String f : failures) {
            System.out.println("FAIL: " + f);
        }
        System.out.println("trace-id java: " + total + " cases, " + accepted + " accepted");
        if (!failures.isEmpty()) {
            System.exit(1);
        }
    }
}
