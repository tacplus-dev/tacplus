// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0
//
// Runtime coverage for the generated Java REST dispatch plane, in the
// main()-style the other generated Java self-tests use.
//
// W2S REQUEST (ingress) validation: a real gRPC backend serves the generated
// CatalogService; the generated RestDispatch.dispatch / dispatchStream are
// driven directly (no hand-rolled dispatch logic) with both an invalid and a
// valid body. The invalid body must be rejected BEFORE the backend is reached;
// the valid body must reach it. The backend hit counters are what make the
// rejection meaningful.
//
// (spec.rest_browser): a browser form target whose form-urlencoded body must
// reach the backend as the request message, and whose response must send the
// browser on with a 303. The generated ROUTES entry, formBodyToJson, dispatch
// and redirectResponse are driven in the order a host's REST handler calls
// them. Nothing here re-implements them.

package com.example.w2svalidate.model.s2sm.restdispatch;

import com.example.w2svalidate.model.types.services.catalog.Catalog;
import com.example.w2svalidate.model.types.services.catalog.CatalogServiceGrpc;
import com.example.w2svalidate.model.types.services.signin.Signin;
import com.example.w2svalidate.model.types.services.signin.SigninServiceGrpc;
import io.grpc.Channel;
import io.grpc.Grpc;
import io.grpc.InsecureChannelCredentials;
import io.grpc.InsecureServerCredentials;
import io.grpc.ManagedChannel;
import io.grpc.Server;
import io.grpc.stub.StreamObserver;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;

public class RestDispatchSelfTest {
    private static int failures = 0;

    private static void check(boolean ok, String message) {
        if (!ok) {
            System.err.println("FAIL: " + message);
            failures++;
        }
    }

    private static final String UNARY_PATH = "/catalog.CatalogService/GetItem";
    private static final String STREAM_PATH = "/catalog.CatalogService/WatchItems";
    private static final String FORM_PATH = "/signin.SigninService/BrokerFormCallback";
    private static final String INVALID_BODY = "{\"owner\":\"not-an-email\"}";
    private static final String VALID_BODY = "{\"owner\":\"owner@example.com\"}";
    private static final String REDIRECT_URL = "https://app.example/signin/done?step=2&from=apple";
    private static final String FORM = "application/x-www-form-urlencoded";

    /** A recorded HTTP answer: what the dispatch plane wrote. */
    static final class Recorder implements RestDispatch.HttpResponse {
        int status = 0;
        final Map<String, String> headers = new LinkedHashMap<>();
        final StringBuilder body = new StringBuilder();
        @Override public void status(int code) { status = code; }
        @Override public void header(String name, String value) { headers.put(name, value); }
        @Override public void write(String chunk) { body.append(chunk); }
        @Override public void flush() {}
    }

    static final class RecordingCatalog extends CatalogServiceGrpc.CatalogServiceImplBase {
        final AtomicInteger unaryHits = new AtomicInteger();
        final AtomicInteger streamHits = new AtomicInteger();

        @Override
        public void getItem(Catalog.GetItemRequest request, StreamObserver<Catalog.GetItemResponse> observer) {
            unaryHits.incrementAndGet();
            observer.onNext(Catalog.GetItemResponse.newBuilder().setOwner(request.getOwner()).build());
            observer.onCompleted();
        }

        @Override
        public void watchItems(Catalog.GetItemRequest request, StreamObserver<Catalog.GetItemResponse> observer) {
            streamHits.incrementAndGet();
            observer.onNext(Catalog.GetItemResponse.newBuilder().setOwner(request.getOwner()).build());
            observer.onCompleted();
        }
    }

    /**
     * Answers every callback with REDIRECT_URL, except a request whose state
     * is "no-redirect", which it answers with no URL at all. Keeps the last
     * request so a test can see exactly what the form body decoded into.
     */
    static final class RecordingSignin extends SigninServiceGrpc.SigninServiceImplBase {
        final AtomicReference<Signin.FormCallbackRequest> last = new AtomicReference<>();

        @Override
        public void brokerFormCallback(Signin.FormCallbackRequest request, StreamObserver<Signin.FormCallbackResponse> observer) {
            last.set(request);
            Signin.FormCallbackResponse.Builder response = Signin.FormCallbackResponse.newBuilder();
            if ("bad-redirect".equals(request.getState())) {
                response.setRedirectUrl("https://app.example/\r\nSet-Cookie: x=1");
            } else if (!"no-redirect".equals(request.getState())) {
                response.setRedirectUrl(REDIRECT_URL);
            }
            observer.onNext(response.build());
            observer.onCompleted();
        }
    }

    /**
     * Hands every service the one loopback channel and no auth. Every route
     * here is a platform route, so every dial must name no tenant.
     */
    static final class FixtureDispatcher implements RestDispatch.Dispatcher {
        private final Channel channel;
        final List<String> tenants = new ArrayList<>();
        FixtureDispatcher(Channel channel) { this.channel = channel; }
        @Override public Channel channel(String serviceId, String tenant) {
            tenants.add(tenant);
            check("".equals(tenant), "a platform route was dialled for tenant \"" + tenant + "\"");
            return channel;
        }
        @Override public String authHeader(String serviceId) { return ""; }
    }

    static final class Backend implements AutoCloseable {
        final Server server;
        final ManagedChannel channel;
        final FixtureDispatcher dispatcher;

        Backend(io.grpc.BindableService service) throws Exception {
            server = Grpc.newServerBuilderForPort(0, InsecureServerCredentials.create()).addService(service).build().start();
            channel = Grpc.newChannelBuilder("127.0.0.1:" + server.getPort(), InsecureChannelCredentials.create()).build();
            dispatcher = new FixtureDispatcher(channel);
        }

        @Override public void close() {
            channel.shutdownNow();
            server.shutdownNow();
        }
    }

    private static RestDispatch.RouteInfo route(String grpcPath) {
        for (RestDispatch.RouteInfo r : RestDispatch.ROUTES) {
            if (r.grpcPath.equals(grpcPath)) {
                return r;
            }
        }
        throw new IllegalStateException("no generated route for " + grpcPath);
    }

    /** One request through the generated seams, in a REST handler's order. */
    private static Recorder post(FixtureDispatcher dispatcher, String contentType, String body) {
        Recorder rec = new Recorder();
        RestDispatch.RouteInfo r = route(FORM_PATH);
        String json;
        try {
            json = RestDispatch.formBodyToJson(r, contentType, body);
        } catch (RestDispatch.HttpError e) {
            e.write(rec);
            return rec;
        }
        String response;
        try {
            response = RestDispatch.dispatch(dispatcher, r.grpcPath, json, "req");
        } catch (RestDispatch.HttpError e) {
            e.write(rec);
            return rec;
        }
        if (!RestDispatch.redirectResponse(r, response, rec)) {
            rec.header("Content-Type", "application/json");
            rec.status(200);
            rec.write(response);
        }
        return rec;
    }

    private static void checkSeeOther(Recorder rec, String what) {
        check(rec.status == 303, what + ": browser form target did not answer 303: " + rec.status + " " + rec.body);
        check(REDIRECT_URL.equals(rec.headers.get("Location")), what + ": 303 Location is not the response's redirect_url: " + rec.headers.get("Location"));
        check("no-store".equals(rec.headers.get("Cache-Control")), what + ": 303 must not be cached");
    }

    // ---- strict REST request decode (tacplus#1275) ----

    // A key the request message does not declare, at any depth, is a 400 naming
    // it, and the backend is never reached. The lenient decode config files use
    // still drops it. (Before tacplus#1275 this behaviour was only inferred.)
    private static void testStrictDecodeRefusesAnUnknownKey() throws Exception {
        RecordingCatalog backend = new RecordingCatalog();
        try (Backend b = new Backend(backend)) {
            String[][] cases = {
                {"{\"owner\":\"owner@example.com\",\"ownr\":\"x\"}", "ownr"},
                {"{\"owner\":\"owner@example.com\",\"filter\":{\"tag\":\"a\",\"tags\":\"b\"}}", "tags"},
                {"{\"owner\":\"owner@example.com\",\"any_of\":[{\"tag\":\"a\"},{\"tga\":\"b\"}]}", "tga"},
                // A message field given a non-object value is refused too, as in Go and Rust.
                {"{\"owner\":\"owner@example.com\",\"filter\":\"x\"}", "filter"},
                // A repeated message field given an object is refused, never skipped.
                {"{\"owner\":\"owner@example.com\",\"any_of\":{\"tga\":\"b\"}}", "any_of"},
            };
            for (String[] c : cases) {
                boolean rejected = false;
                try {
                    RestDispatch.dispatch(b.dispatcher, UNARY_PATH, c[0], "req-unknown");
                } catch (RestDispatch.HttpError e) {
                    rejected = true;
                    check(e.status == 400, "unknown key " + c[1] + " refused with wrong status: " + e.status + " " + e.body);
                    check(e.body.contains(c[1]), "the refusal must name " + c[1] + ": " + e.body);
                }
                check(rejected, "a body with unknown key " + c[1] + " must be refused");
            }
            check(backend.unaryHits.get() == 0, "a body with an unknown key reached the backend service");

            String declared = "{\"owner\":\"owner@example.com\",\"filter\":{\"tag\":\"a\"},\"anyOf\":[{\"tag\":\"b\"}]}";
            RestDispatch.dispatch(b.dispatcher, UNARY_PATH, declared, "req-declared");
            check(backend.unaryHits.get() == 1, "a body naming only declared keys did not reach the backend service");
        }
        String unknown = "{\"owner\":\"owner@example.com\",\"ownr\":\"x\"}";
        Catalog.GetItemRequest lenient = com.example.w2svalidate.model.types.services.catalog.Helpers.getItemRequestFromJson(unknown);
        check("owner@example.com".equals(lenient.getOwner()), "the lenient decode must still drop an unknown key");
        boolean strictRefused = false;
        try {
            com.example.w2svalidate.model.types.services.catalog.Helpers.getItemRequestFromJsonStrict(unknown);
        } catch (com.example.w2svalidate.model.types.sys.errors.ProtoException e) {
            strictRefused = true;
        }
        check(strictRefused, "the strict decode must refuse an unknown key");
        // The lenient decode drops no value (AP-21, tacplus#1295): it refuses a
        // value of the wrong shape, as Go's and Rust's do.
        boolean wrongShapeRefused = false;
        try {
            com.example.w2svalidate.model.types.services.catalog.Helpers.getItemRequestFromJson(
                "{\"owner\":\"owner@example.com\",\"kinds\":{\"a\":\"b\"},\"limit\":[1]}");
        } catch (com.example.w2svalidate.model.types.sys.errors.ProtoException e) {
            wrongShapeRefused = true;
        }
        check(wrongShapeRefused, "the lenient decode must refuse a value of the wrong shape");
    }

    // The vectors the Go and Rust twins run too (rest_strict_decode_vectors.json,
    // whose path run.sh passes in tacplus.restStrictVectors): key spellings, and
    // scalar containers and scalars given the wrong JSON shape. A language the
    // case's refused does not name accepts the body.
    private static void testStrictDecodeVectors() throws Exception {
        String path = System.getProperty("tacplus.restStrictVectors");
        check(path != null, "tacplus.restStrictVectors is not set");
        com.google.gson.JsonArray cases = com.google.gson.JsonParser.parseString(
            java.nio.file.Files.readString(java.nio.file.Path.of(path))).getAsJsonObject().getAsJsonArray("cases");
        check(cases.size() > 0, "no strict decode vectors");
        RecordingCatalog backend = new RecordingCatalog();
        try (Backend b = new Backend(backend)) {
            for (com.google.gson.JsonElement e : cases) {
                com.google.gson.JsonObject c = e.getAsJsonObject();
                String name = c.get("name").getAsString();
                com.google.gson.JsonElement want = c.getAsJsonObject("refused").get("java");
                int before = backend.unaryHits.get();
                long start = System.nanoTime();
                try {
                    RestDispatch.dispatch(b.dispatcher, UNARY_PATH, c.get("body").getAsString(), "req-vector");
                    check(want == null, name + ": want a 400 containing \"" + (want == null ? "" : want.getAsString()) + "\", the body was accepted");
                    check(want != null || backend.unaryHits.get() == before + 1, name + ": the accepted body did not reach the backend service");
                } catch (RestDispatch.HttpError err) {
                    check(want != null, name + ": want the body accepted, got " + err.status + " " + err.body);
                    if (want != null) {
                        check(err.status == 400, name + ": refused with wrong status: " + err.status + " " + err.body);
                        check(err.body.contains(want.getAsString()), name + ": the refusal must contain \"" + want.getAsString() + "\": " + err.body);
                    }
                    check(backend.unaryHits.get() == before, name + ": a refused body reached the backend service");
                }
                // A body's cost must not grow with what its numbers spell: an
                // integer such as 1e100000000 takes BigInteger tens of seconds
                // to build (28 s measured in the 2-CPU build container), which
                // the strict check's digit bound refuses first.
                long ms = (System.nanoTime() - start) / 1_000_000;
                check(ms < 5_000, name + ": answered in " + ms + " ms, past the 5 s budget");
            }
        }
    }

    // ---- W2S request validation ----

    private static void testUnaryDispatchValidatesRequestBeforeForwarding() throws Exception {
        RecordingCatalog backend = new RecordingCatalog();
        try (Backend b = new Backend(backend)) {
            boolean rejected = false;
            try {
                RestDispatch.dispatch(b.dispatcher, UNARY_PATH, INVALID_BODY, "req-invalid");
            } catch (RestDispatch.HttpError e) {
                rejected = true;
                check(e.status == 400, "invalid request rejected with wrong status: " + e.status + " " + e.body);
                check(e.body.contains("request validation failed"), "invalid request rejected for the wrong reason: " + e.body);
            }
            check(rejected, "invalid request body must be rejected, not forwarded");
            check(backend.unaryHits.get() == 0, "invalid request reached the backend service");

            // Positive control: the same seam must still forward a valid request.
            String ok = RestDispatch.dispatch(b.dispatcher, UNARY_PATH, VALID_BODY, "req-valid");
            check(ok.contains("owner@example.com"), "valid response did not carry the request owner: " + ok);
            check(backend.unaryHits.get() == 1, "valid request did not reach the backend service");
        }
    }

    private static void testStreamDispatchValidatesRequestBeforeForwarding() throws Exception {
        RecordingCatalog backend = new RecordingCatalog();
        try (Backend b = new Backend(backend)) {
            Recorder rejected = new Recorder();
            RestDispatch.dispatchStream(b.dispatcher, STREAM_PATH, INVALID_BODY, "sse-invalid", rejected);
            check(rejected.status == 400, "invalid SSE request was not rejected: " + rejected.status + " " + rejected.body);
            check(rejected.body.toString().contains("request validation failed"), "invalid SSE request rejected for the wrong reason: " + rejected.body);
            check(backend.streamHits.get() == 0, "invalid SSE request reached the backend service");

            // Positive control: the same seam must still open a valid stream.
            Recorder ok = new Recorder();
            RestDispatch.dispatchStream(b.dispatcher, STREAM_PATH, VALID_BODY, "sse-valid", ok);
            check(ok.status == 200, "valid SSE request was not accepted: " + ok.status + " " + ok.body);
            check("text/event-stream".equals(ok.headers.get("Content-Type")), "valid SSE request did not answer an event stream");
            String body = ok.body.toString();
            check(body.contains("data: ") && body.contains("owner@example.com"), "valid SSE stream did not carry the request owner: " + body);
            check(backend.streamHits.get() == 1, "valid SSE request did not reach the backend service");
        }
    }

    // ---- (spec.rest_browser) ----

    private static void testRoutesCarryTheAnnotation() {
        RestDispatch.RouteInfo form = route(FORM_PATH);
        check(form.formBody, "rest_browser form_body not emitted into ROUTES");
        // The route table carries the proto3 JSON name in every language; the
        // Java Helpers emit the proto field name, which the lookup also accepts.
        check("redirectUrl".equals(form.redirectField) && "redirect_url".equals(form.redirectFieldProto),
            "rest_browser redirect_field = " + form.redirectField + " / " + form.redirectFieldProto + ", want redirectUrl / redirect_url");
        check(form.authPolicy == RestDispatch.AuthPolicy.NO_AUTH, "RPC_FLAG_PUBLIC_NO_AUTH must plan NO_AUTH");

        RestDispatch.RouteInfo jsonOnly = route(UNARY_PATH);
        check(!jsonOnly.formBody, "a route without rest_browser must stay JSON-only");
        check(jsonOnly.redirectField.isEmpty(), "a route without rest_browser must answer JSON");
        check(jsonOnly.authPolicy == RestDispatch.AuthPolicy.ANY_USER, "RPC_FLAG_AUTH_ANY_USER must plan ANY_USER");
    }

    private static void testFormBodyDecodesIntoTheRequest() throws Exception {
        RecordingSignin backend = new RecordingSignin();
        try (Backend b = new Backend(backend)) {
            // Percent-escapes and '+' decode; user is left out and stays unset.
            Recorder rec = post(b.dispatcher, "application/x-www-form-urlencoded; charset=UTF-8",
                "code=c%2Fd%2Be%3D&state=s+t%26u&id_token=eyJ.a%2Eb");
            checkSeeOther(rec, "form post");
            Signin.FormCallbackRequest got = backend.last.get();
            check(got != null, "form post never reached the backend");
            if (got != null) {
                check("c/d+e=".equals(got.getCode()) && "s t&u".equals(got.getState()) && "eyJ.a.b".equals(got.getIdToken()),
                    "form body decoded wrongly: code=" + got.getCode() + " state=" + got.getState() + " id_token=" + got.getIdToken());
                check(got.getUser().isEmpty(), "a field the form leaves out must stay unset, got user=" + got.getUser());
            }
        }
    }

    private static void testFormBodyRefusesARepeatedField() throws Exception {
        RecordingSignin backend = new RecordingSignin();
        try (Backend b = new Backend(backend)) {
            Recorder rec = post(b.dispatcher, FORM, "code=one&state=s&code=two");
            check(rec.status == 400, "repeated field was not refused: " + rec.status + " " + rec.body);
            check(rec.body.toString().contains("code sent more than once"), "wrong refusal: " + rec.body);
            check(backend.last.get() == null, "a refused form post reached the backend");
        }
    }

    private static void testFormBodyIgnoresAFieldTheRequestLacks() throws Exception {
        // Exactly what the JSON path does with an unknown key: it is dropped,
        // and the declared fields still arrive (an IdP's error= post must not 400).
        RecordingSignin backend = new RecordingSignin();
        try (Backend b = new Backend(backend)) {
            Recorder rec = post(b.dispatcher, FORM, "code=c&error=user_cancelled_authorize");
            checkSeeOther(rec, "unknown field");
            Signin.FormCallbackRequest got = backend.last.get();
            check(got != null && "c".equals(got.getCode()), "declared field did not arrive beside the unknown one");
        }
    }

    private static void testJsonBodyIsUnchanged() throws Exception {
        // A JSON request to a form route takes the JSON path exactly as before.
        String json = "{\"code\":\"c\",\"state\":\"s\"}";
        check(json.equals(RestDispatch.formBodyToJson(route(FORM_PATH), "application/json", json)), "a JSON body must pass through");
        check(json.equals(RestDispatch.formBodyToJson(route(FORM_PATH), null, json)), "a body with no content type must pass through");
        // A form content type on a route without form_body is not decoded either.
        String form = "owner=a%40b.example";
        check(form.equals(RestDispatch.formBodyToJson(route(UNARY_PATH), FORM, form)), "a non-form route must pass its body through");

        RecordingSignin backend = new RecordingSignin();
        try (Backend b = new Backend(backend)) {
            Recorder rec = post(b.dispatcher, "application/json", json);
            checkSeeOther(rec, "JSON post");
            Signin.FormCallbackRequest got = backend.last.get();
            check(got != null && "c".equals(got.getCode()) && "s".equals(got.getState()), "JSON body decoded wrongly");
        }
    }

    private static void testRedirectWithoutAUrlIsABackendFault() throws Exception {
        try (Backend b = new Backend(new RecordingSignin())) {
            Recorder rec = post(b.dispatcher, FORM, "state=no-redirect");
            check(rec.status == 502, "a redirect response without a URL must be a 502: " + rec.status + " " + rec.body);
            check(!rec.headers.containsKey("Location"), "a 502 must not carry a Location");
        }
    }

    private static void testRedirectWithAnInvalidHeaderValueIsABackendFault() throws Exception {
        try (Backend b = new Backend(new RecordingSignin())) {
            Recorder rec = post(b.dispatcher, FORM, "state=bad-redirect");
            check(rec.status == 502, "a redirect URL that is not a header value must be a 502: " + rec.status + " " + rec.body);
            check(!rec.headers.containsKey("Location"), "a 502 must not carry a Location");
        }
    }

    private static void testJsonRouteAnswersJson() {
        Recorder rec = new Recorder();
        check(!RestDispatch.redirectResponse(route(UNARY_PATH), "{\"owner\":\"a@b.example\"}", rec),
            "a route without redirect_field must answer its JSON");
    }

    // ---- (spec.rpc).route_field (issue #170) ----

    /**
     * A platform route carries no route field and never names a tenant; a
     * routed route's tid is checked by the generated helpers, from a decoded
     * value or from the raw frame the gateway's gRPC proxy holds.
     */
    private static void testRouteTenantHelpers() throws Exception {
        RestDispatch.RouteInfo platform = route(UNARY_PATH);
        check(platform.routeField.isEmpty() && platform.routeFieldJson.isEmpty() && platform.routeFieldNumber == 0,
            "a platform route must carry no route field");
        check(RestDispatch.routeTenant(platform, "").isEmpty(), "a platform route routes to no tenant");
        check(RestDispatch.routeTenantFromWire(new byte[] {(byte) 0xff}, platform).isEmpty(),
            "a platform route must not read the frame");

        RestDispatch.RouteInfo routed = new RestDispatch.RouteInfo("/crew/CrewService/Hail", "/crew.CrewService/Hail", "crew", "",
            List.of("POST"), RestDispatch.AuthPolicy.ENTITLED, List.of(), "", false, false, "", false, "", "",
            "target_tenant", "targetTenant", 3);
        check("aaaaaaaa".equals(RestDispatch.routeTenant(routed, "aaaaaaaa")), "a tid routes to its tenant");
        check(RestDispatch.validTenantId("a1b2c3d4") && !RestDispatch.validTenantId("A1B2C3D4"), "validTenantId is [0-9a-z]{8}");
        for (String bad : new String[] {"", "aaaaaaa", "AAAAAAAA", " aaaaaaaa"}) {
            try {
                RestDispatch.routeTenant(routed, bad);
                check(false, "route field \"" + bad + "\" must be refused");
            } catch (RestDispatch.HttpError e) {
                check(e.status == 400 && e.body.contains("target_tenant"), "route field refusal must be a 400 naming the field: " + e.status + " " + e.body);
            }
        }
        // field 1 = "x", field 3 = "aaaaaaaa", field 3 = "bbbbbbbb": the last wins.
        byte[] frame = {0x0a, 1, 'x', 0x1a, 8, 'a', 'a', 'a', 'a', 'a', 'a', 'a', 'a', 0x1a, 8, 'b', 'b', 'b', 'b', 'b', 'b', 'b', 'b'};
        check("bbbbbbbb".equals(RestDispatch.routeTenantFromWire(frame, routed)), "the last route field on the wire wins");
        for (byte[] bad : new byte[][] {{}, {0x0a, 1, 'x'}, {0x1a, 9, 'a'}, {0x1a, 2, 'A', 'A'}}) {
            try {
                RestDispatch.routeTenantFromWire(bad, routed);
                check(false, "a frame without a valid route field must be refused");
            } catch (io.grpc.StatusException e) {
                check(e.getStatus().getCode() == io.grpc.Status.Code.INVALID_ARGUMENT, "wire refusal must be INVALID_ARGUMENT: " + e.getStatus());
            }
        }
    }

    public static void main(String[] args) throws Exception {
        List<String> ran = new ArrayList<>();
        testUnaryDispatchValidatesRequestBeforeForwarding(); ran.add("unary request validation");
        testStreamDispatchValidatesRequestBeforeForwarding(); ran.add("stream request validation");
        testRoutesCarryTheAnnotation(); ran.add("rest_browser routes");
        testFormBodyDecodesIntoTheRequest(); ran.add("form body decode");
        testFormBodyRefusesARepeatedField(); ran.add("form body repeated field");
        testFormBodyIgnoresAFieldTheRequestLacks(); ran.add("form body unknown field");
        testJsonBodyIsUnchanged(); ran.add("JSON body unchanged");
        testRedirectWithoutAUrlIsABackendFault(); ran.add("redirect without URL");
        testRedirectWithAnInvalidHeaderValueIsABackendFault(); ran.add("redirect with invalid header value");
        testJsonRouteAnswersJson(); ran.add("JSON route answers JSON");
        testRouteTenantHelpers(); ran.add("route tenant helpers");
        testStrictDecodeRefusesAnUnknownKey(); ran.add("strict request decode");
        testStrictDecodeVectors(); ran.add("strict request decode vectors");
        if (failures > 0) {
            System.err.println("RestDispatchSelfTest: " + failures + " failure(s) across " + ran);
            System.exit(1);
        }
        System.out.println("RestDispatchSelfTest: OK (" + ran.size() + " checks)");
    }
}
