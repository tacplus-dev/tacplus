// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/tmplutil"
	"github.com/tacplus-dev/tacplus/pkg/internal/tactype"
)

// pyHTTPClientHeadersDriver drives the rendered TypedClient and Adapter
// against a local server that records every request.
const pyHTTPClientHeadersDriver = `import base64, http.server, logging, os, ssl, sys, threading
sys.path.insert(0, sys.argv[1])
from stubbase.types.sys.httpclient import httpclient_pb2
from stubbase.types.sys.errors.exceptions import ProtoError, CODE_UNAUTHENTICATED, CODE_NOT_FOUND, CODE_ALREADY_EXISTS, CODE_INVALID_ARGUMENT, CODE_INTERNAL, unauthenticated
from stubbase.chassis.httpclient import TypedClient, TypedResponse, Adapter, HttpStatusError


class Server:
    """A local server answering request n (from 1) with status(n), headers(n) and body."""

    def __init__(self, status, body=b"", headers=lambda n: []):
        self.seen = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def handle_one(self):
                n = int(self.headers.get("Content-Length") or 0)
                outer.seen.append({
                    "method": self.command,
                    "authorization": self.headers.get("Authorization"),
                    "api_key": self.headers.get("X-Api-Key"),
                    "accept": self.headers.get("Accept"),
                    "content_type": self.headers.get_all("Content-Type"),
                    "host": self.headers.get("Host"),
                    "body": self.rfile.read(n).decode(),
                })
                code = status(len(outer.seen))
                self.send_response(code)
                self.send_header("X-Request-Id", "req-%d" % code)
                for name, value in headers(len(outer.seen)):
                    self.send_header(name, value)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            do_GET = do_POST = do_PUT = do_PATCH = do_DELETE = handle_one

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.host = "127.0.0.1:%d" % self.httpd.server_address[1]
        self.url = "http://%s/" % self.host

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.httpd.shutdown()


# The client trusts only its configured roots (tacplus#1300), and a client with none fails
# construction: every client here trusts the TLS checks' self-signed certificate.
with open(os.path.join(sys.argv[1], "tls", "cert.pem"), "rb") as f:
    ROOTS = [httpclient_pb2.X509Cert(base64=base64.b64encode(f.read()).decode())]


def client(provider=None):
    retry = httpclient_pb2.RetryConfig(max_retries=3, initial_backoff_ms=1, max_backoff_ms=5,
                                       backoff_multiplier=2.0, retryable_status_codes=[401, 503])
    return TypedClient(httpclient_pb2.HttpClientConfig(retry_config=retry, root_certs=ROOTS), header_provider=provider)


def rotating(calls):
    def provider():
        calls.append(1)
        return {"Authorization": "Bearer token-%d" % len(calls), "Accept": "application/json"}
    return provider


def failure(call):
    try:
        call()
    except ProtoError as e:
        return e
    raise AssertionError("call did not fail")


# The provider is called before every attempt: each retry carries the value it returns then.
with Server(lambda n: 503 if n < 3 else 200, b"ok") as s:
    calls = []
    assert Adapter(client(rotating(calls))).do_get(s.url, lambda b: b) == b"ok"
    assert [r["authorization"] for r in s.seen] == ["Bearer token-1", "Bearer token-2", "Bearer token-3"], s.seen
    assert all(r["accept"] == "application/json" for r in s.seen), s.seen
    assert len(calls) == 3, calls

# A per-call provider replaces the client's for that call only.
with Server(lambda n: 200, b"{}") as s:
    a = Adapter(client(lambda: {"Authorization": "Bearer client"}))
    a.do_get(s.url, lambda b: b, headers=lambda: {"Authorization": "Bearer call"})
    a.do_post_with_response(s.url, b"{}", lambda b: b)
    assert [r["authorization"] for r in s.seen] == ["Bearer call", "Bearer client"], s.seen

# A 401 is not retried, even though the retry config lists it: one attempt, one provider call.
with Server(lambda n: 401) as s:
    calls = []
    e = failure(lambda: Adapter(client(rotating(calls))).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_UNAUTHENTICATED, e
    assert len(s.seen) == 1 and len(calls) == 1, (s.seen, calls)

# A provider failure fails the call before a request is sent, and is not retried.
with Server(lambda n: 200) as s:
    calls = []
    def broken():
        calls.append(1)
        raise OSError("token file unreadable")
    e = failure(lambda: Adapter(client(broken)).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_INTERNAL and len(calls) == 1, (e, calls)
    assert s.seen == [], s.seen
    # A ProtoError from the provider is an INTERNAL one too, with it as the cause.
    expired_error = unauthenticated("token expired")
    def expired():
        raise expired_error
    e = failure(lambda: Adapter(client(expired)).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_INTERNAL and e is not expired_error and e.__cause__ is expired_error, (e, e.__cause__)
    assert s.seen == [], s.seen

# A provider whose own HTTP call fails with a status error (a token endpoint answering 404) fails
# the call with an INTERNAL ProtoError that is not an HttpStatusError: the token endpoint's 404,
# headers and body are not the resource's. The provider's exception is the cause.
with Server(lambda n: 404, b"no such token") as token, Server(lambda n: 200) as resource:
    token_client = Adapter(client())
    def from_token_endpoint():
        token_client.do_get(token.url, lambda b: b)
        return {"Authorization": "Bearer t"}
    a = Adapter(client(from_token_endpoint))
    plain = client()
    for name, call in [
        ("Adapter GET", lambda: a.do_get(resource.url, lambda b: b)),
        ("Adapter POST", lambda: a.do_post_response(resource.url, b"{}", lambda b: b)),
        ("Adapter PATCH", lambda: a.do_mutation("PATCH", resource.url, b"{}")),
        ("per-call GET", lambda: plain.do_get_response(resource.url, lambda b: b, headers=from_token_endpoint)),
    ]:
        e = failure(call)
        assert not isinstance(e, HttpStatusError), (name, "the provider's status reads as the call's", repr(e))
        assert e.error.code == CODE_INTERNAL, (name, e.error.code)
        assert isinstance(e.__cause__, HttpStatusError) and e.__cause__.status_code == 404, (name, repr(e.__cause__))
    assert len(token.seen) == 4, token.seen
    assert resource.seen == [], resource.seen

# A value requests refuses (a token read with its newline) fails the call without the value in the error.
with Server(lambda n: 200) as s:
    e = failure(lambda: Adapter(client(lambda: {"Authorization": "Bearer secret-token-value\n"})).do_get(s.url, lambda b: b))
    assert "secret-token-value" not in str(e) and e.__cause__ is None and e.__context__ is None, (str(e), e.__context__)
    assert s.seen == [], s.seen

# A value outside latin-1 (a token file read with its byte-order mark) cannot be sent: the call
# fails before sending, as an invalid value, not a network error, so it is not retried, and the
# value stays out of the error.
with Server(lambda n: 200) as s:
    calls = []
    def bom():
        calls.append(1)
        return {"Authorization": "Bearer \ufeffsecret-token-value"}
    e = failure(lambda: Adapter(client(bom)).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_INTERNAL and "invalid value" in str(e) and "secret-token-value" not in str(e), str(e)
    assert e.__cause__ is None and e.__context__ is None, e.__context__
    assert s.seen == [] and len(calls) == 1, (s.seen, calls)

# A header name that is neither str nor bytes fails the call with a ProtoError.
with Server(lambda n: 200) as s:
    e = failure(lambda: Adapter(client(lambda: {7: "secret-token-value"})).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_INTERNAL and "secret-token-value" not in str(e), e
    assert s.seen == [], s.seen

# A bytes header name is filtered like a str one.
with Server(lambda n: 200) as s:
    Adapter(client(lambda: {b"Host": "evil.example", "Authorization": "Bearer t"})).do_get(s.url, lambda b: b)
    assert s.seen[0]["host"] == s.host, s.seen

# A call with a header provider does not follow redirects, so the provider's headers (an API key
# here, not only Authorization) never reach another origin: not another host, not another port, not
# plain HTTP after HTTPS. The redirect ends the call with an HttpStatusError. Without a provider,
# redirects are followed.
TLS = os.path.join(sys.argv[1], "tls")


class Redirector:
    """A local server answering every request with a 307 to location, over TLS when tls is set."""

    def __init__(self, location, tls=False):
        class Handler(http.server.BaseHTTPRequestHandler):
            def handle_one(self):
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                self.send_response(307)
                self.send_header("Location", location)
                self.send_header("Content-Length", "0")
                self.end_headers()

            do_GET = do_POST = do_PATCH = handle_one

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        scheme = "http"
        if tls:
            ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            ctx.load_cert_chain(os.path.join(TLS, "cert.pem"), os.path.join(TLS, "key.pem"))
            self.httpd.socket = ctx.wrap_socket(self.httpd.socket, server_side=True)
            scheme = "https"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.url = "%s://127.0.0.1:%d/" % (scheme, self.httpd.server_address[1])


def tls_client(provider=None):
    # The client trusts the TLS server through its configuration's root certificates.
    return client(provider)


with Server(lambda n: 200, b"target") as target:
    # 127.0.0.1 and localhost are different hosts; two local servers differ only in port.
    redirectors = [("other host", Redirector(target.url.replace("127.0.0.1", "localhost"))),
                   ("other port", Redirector(target.url)),
                   ("https to http", Redirector(target.url, tls=True))]
    try:
        calls = {
            # The client's provider, through an Adapter, and a per-call one on the client.
            "Adapter GET": lambda url, p: Adapter(tls_client(p)).do_get_response(url, lambda b: b).status_code,
            "POST": lambda url, p: tls_client().do_post_response(url, b"{}", lambda b: b, headers=p).status_code,
            "PATCH": lambda url, p: tls_client().do_mutation("PATCH", url, b"{}", headers=p),
        }
        for name, call in calls.items():
            for kind, r in redirectors:
                del target.seen[:]
                e = failure(lambda: call(r.url, lambda: {"X-Api-Key": "secret-api-key"}))
                assert target.seen == [], (name, kind, "followed with a provider", target.seen)
                assert isinstance(e, HttpStatusError) and e.status_code == 307, (name, kind, repr(e))
                call(r.url, None)
                assert len(target.seen) == 1, (name, kind, "not followed without a provider", target.seen)
    finally:
        for _, r in redirectors:
            r.httpd.shutdown()

# An unfollowed redirect on a call with a header provider is an HttpStatusError (INTERNAL)
# carrying the status, the headers (Location among them) and the body, never a deserialization
# error or, for a mutation, a success; it is not retried, even when the retry config lists its
# status, and its repr shows no header value.
LOCATION = "https://elsewhere.example/moved-here"
def strict(b):
    raise ValueError("not a body: %r" % b)
retry_308 = httpclient_pb2.RetryConfig(max_retries=3, initial_backoff_ms=1, max_backoff_ms=5,
                                      backoff_multiplier=2.0, retryable_status_codes=[308, 503])
with Server(lambda n: 308, b"moved", lambda n: [("Location", LOCATION)]) as s:
    a = Adapter(TypedClient(httpclient_pb2.HttpClientConfig(retry_config=retry_308, root_certs=ROOTS), header_provider=lambda: {"X-Api-Key": "k"}))
    plain = TypedClient(httpclient_pb2.HttpClientConfig(retry_config=retry_308, root_certs=ROOTS))
    key = lambda: {"X-Api-Key": "k"}
    for name, call in [
        ("Adapter GET", lambda: a.do_get(s.url, strict)),
        ("Adapter GET response", lambda: a.do_get_response(s.url, strict)),
        ("Adapter POST", lambda: a.do_post_with_response(s.url, b"{}", strict)),
        ("Adapter POST response", lambda: a.do_post_response(s.url, b"{}", strict)),
        ("Adapter PATCH", lambda: a.do_mutation("PATCH", s.url, b"{}")),
        ("Adapter DELETE", lambda: a.do_mutation("DELETE", s.url, None)),
        ("GET response", lambda: plain.do_get_response(s.url, strict, headers=key)),
        ("POST response", lambda: plain.do_post_response(s.url, b"{}", strict, headers=key)),
        ("PUT", lambda: plain.do_mutation("PUT", s.url, b"{}", headers=key)),
    ]:
        del s.seen[:]
        e = failure(call)
        assert isinstance(e, HttpStatusError), (name, repr(e))
        assert e.status_code == 308 and e.headers["location"] == LOCATION and e.body == b"moved", (name, e.status_code, e.body)
        assert e.error.code == CODE_INTERNAL, (name, e.error.code)
        # Only the GET calls can tell a retried redirect apart: POST and mutations are single-attempt anyway.
        assert len(s.seen) == 1, (name, "a redirect is not retried", s.seen)
        assert LOCATION not in repr(e) and LOCATION not in str(e), (name, repr(e))

# A redirect (3xx) the call ends on is an HttpStatusError without a header provider too: a 300
# and a 304, which requests does not follow, and a 3xx without Location. Never a deserialization
# error or, for a mutation, a success.
for status, body, extra in [(300, b"final 300", [("Location", "/choice")]), (304, b"", []), (302, b"final 302", [])]:
    with Server(lambda n: status, body, lambda n: extra) as s:
        a = Adapter(client())
        for name, call in [
            ("Adapter GET", lambda: a.do_get(s.url, strict)),
            ("Adapter POST", lambda: a.do_post_with_response(s.url, b"{}", strict)),
            ("Adapter PATCH", lambda: a.do_mutation("PATCH", s.url, b"{}")),
            ("Adapter DELETE", lambda: a.do_mutation("DELETE", s.url, None)),
            ("GET response", lambda: client().do_get_response(s.url, strict)),
        ]:
            del s.seen[:]
            e = failure(call)
            assert isinstance(e, HttpStatusError), (status, name, repr(e))
            assert e.status_code == status and e.body == body and e.headers["x-request-id"] == "req-%d" % status, (status, name, e.status_code, e.body)
            assert e.error.code == CODE_INTERNAL, (status, name, e.error.code)
            assert len(s.seen) == 1, (status, name, s.seen)

# A content type the client cannot send (a character outside latin-1, a newline) is refused as an
# invalid argument before any request, not failed as a network error.
with Server(lambda n: 200) as s:
    a = Adapter(client())
    for content_type in ["application/json; charset=\u2603", "application/json\nX-Injected: 1"]:
        for name, call in [
            ("POST", lambda: a.do_post_response(s.url, b"{}", lambda b: b, content_type=content_type)),
            ("PATCH", lambda: a.do_mutation("PATCH", s.url, b"{}", content_type=content_type)),
        ]:
            e = failure(call)
            assert e.error.code == CODE_INVALID_ARGUMENT and "content_type" in str(e), (name, repr(content_type), str(e))
    assert s.seen == [], s.seen

# The provider cannot set Content-Type, Content-Length or Host; a mutation's or POST's content type is the caller's.
with Server(lambda n: 200) as s:
    a = Adapter(client(lambda: {"content-type": "text/plain", "Content-Length": "1",
                                "Host": "evil.example", "Authorization": "Bearer t"}))
    body = '{"metadata":{"labels":{"a":"b"}}}'
    a.do_mutation("PATCH", s.url, body.encode(), content_type="application/merge-patch+json")
    a.do_mutation("PUT", s.url, body.encode())
    a.do_post_with_response(s.url, body.encode(), lambda b: b, content_type="application/apply-patch+yaml")
    assert len(s.seen) == 3, s.seen
    for r, method, ct in zip(s.seen, ["PATCH", "PUT", "POST"],
                             ["application/merge-patch+json", "application/json", "application/apply-patch+yaml"]):
        assert r["method"] == method and r["content_type"] == [ct] and r["host"] == s.host, r
        assert r["authorization"] == "Bearer t" and r["body"] == body, r
    # Without a body the client sets no Content-Type, and the provider's is still dropped.
    a.do_mutation("DELETE", s.url, None)
    assert s.seen[3]["method"] == "DELETE" and s.seen[3]["content_type"] is None, s.seen[3]

# A reserved name with trailing whitespace is not a valid header name: the call fails before sending.
# An invalid name, here a whole "Authorization: Bearer ..." line, is not echoed in the error.
for bad in ({"Content-Length ": "1"}, {"Authorization: Bearer secret-token-value": "x"}):
    with Server(lambda n: 200) as s:
        e = failure(lambda: Adapter(client(lambda: bad)).do_get(s.url, lambda b: b))
        assert e.error.code == CODE_INTERNAL and "secret-token-value" not in str(e), e
        assert e.__cause__ is None and e.__context__ is None, e
        assert s.seen == [], s.seen

# 404 and 409 surface the status and the body; 409 is a conflict (ALREADY_EXISTS).
for status, body, code in [
    (404, b'{"kind":"Status","reason":"NotFound","details":{"name":"t1"}}', CODE_NOT_FOUND),
    (409, b'{"kind":"Status","reason":"AlreadyExists"}', CODE_ALREADY_EXISTS),
    (400, b"bad", CODE_INVALID_ARGUMENT),
    (403, b"no", CODE_UNAUTHENTICATED),
    (500, b"boom", CODE_INTERNAL),
]:
    with Server(lambda n: status, body) as s:
        a = Adapter(client())
        for e in [failure(lambda: a.do_get(s.url, lambda b: b)),
                  failure(lambda: a.do_post_with_response(s.url, b"{}", lambda b: b)),
                  failure(lambda: a.do_mutation("PATCH", s.url, b"{}")),
                  failure(lambda: a.do_get_response(s.url, lambda b: b)),
                  failure(lambda: a.do_post_response(s.url, b"{}", lambda b: b))]:
            assert isinstance(e, HttpStatusError), (status, repr(e))
            assert e.status_code == status and e.body == body and e.error.code == code, (status, e.status_code, e.body, e.error.code)
            assert e.headers["x-request-id"] == "req-%d" % status, (status, e.headers)
        assert len(s.seen) == 5, (status, "a status the retry config does not list is one attempt per call", s.seen)
e = failure(lambda: Adapter(client()).do_get("http://127.0.0.1:1/", lambda b: b))
assert not isinstance(e, HttpStatusError), repr(e)

# The response variants return the decoded body with the status code and the headers of the
# response that ended the call: a registry's Link header, a JWKS endpoint's Cache-Control.
def tag_headers(n):
    h = [("X-Attempt", str(n))]
    if n > 1:
        h += [("Link", '</v2/tags/list?last=b&n=2>; rel="next"'), ("Cache-Control", "max-age=300")]
    return h
for get in (lambda c, url: Adapter(c).do_get_response(url, lambda b: b),
            lambda c, url: c.do_get_response(url, lambda b: b)):
    with Server(lambda n: 503 if n == 1 else 200, b'{"tags":["a","b"]}', tag_headers) as s:
        r = get(client(), s.url)
        assert isinstance(r, TypedResponse), repr(r)
        assert r.status_code == 200 and r.body == b'{"tags":["a","b"]}', (r.status_code, r.body)
        assert r.headers["link"] == '</v2/tags/list?last=b&n=2>; rel="next"', r.headers
        assert r.headers["Cache-Control"] == "max-age=300", r.headers
        # The headers are the final attempt's, not the 503's.
        assert r.headers["X-Attempt"] == "2", r.headers

# A token endpoint (OAuth/STS) takes an application/x-www-form-urlencoded body and answers with
# JSON the caller reads: do_post_response sends the caller's content type and returns the body
# with the response's headers.
FORM = b"grant_type=client_credentials&scope=read+write"
for post in (lambda c, url: Adapter(c).do_post_response(url, FORM, lambda b: b, content_type="application/x-www-form-urlencoded"),
             lambda c, url: c.do_post_response(url, FORM, lambda b: b, content_type="application/x-www-form-urlencoded")):
    with Server(lambda n: 200, b'{"access_token":"at","expires_in":3600}',
                lambda n: [("Cache-Control", "no-store")]) as s:
        r = post(client(), s.url)
        assert s.seen[0]["content_type"] == ["application/x-www-form-urlencoded"], s.seen
        assert s.seen[0]["body"] == FORM.decode(), s.seen
        assert r.status_code == 200 and r.body == b'{"access_token":"at","expires_in":3600}', (r.status_code, r.body)
        assert r.headers["cache-control"] == "no-store", r.headers

# Header values never reach the logs, at trace level included.
records = []
class Capture(logging.Handler):
    def emit(self, record):
        records.append(record.getMessage() + repr(record.args))
root = logging.getLogger()
root.addHandler(Capture(level=1))
root.setLevel(1)
SECRET = "secret-header-value"
statuses = [503, 200, 409, 404]
# The responses carry a secret too: a response header value is not logged either, nor shown by
# the repr of a response or of a status error.
shown = []
with Server(lambda n: statuses[(n - 1) % len(statuses)], b'{"echo":"response"}',
            lambda n: [("Set-Cookie", "session=" + SECRET), ("Content-Type", "application/json")]) as s:
    a = Adapter(client(lambda: {"Authorization": "Bearer " + SECRET, "X-Api-Key": SECRET}))
    for _ in range(4):
        for call in [lambda: a.do_get(s.url, lambda b: b),
                     lambda: a.do_post_with_response(s.url, b'{"post":"body"}', lambda b: b),
                     lambda: a.do_mutation("PATCH", s.url, b'{"patch":"body"}', content_type="application/merge-patch+json"),
                     lambda: shown.append(a.do_get_response(s.url, lambda b: b))]:
            try:
                call()
            except HttpStatusError as e:
                assert e.headers["set-cookie"] == "session=" + SECRET, e.headers
                shown.append(e)
            except ProtoError:
                pass
assert any(isinstance(x, TypedResponse) for x in shown) and any(isinstance(x, HttpStatusError) for x in shown), shown
for x in shown:
    assert SECRET not in repr(x) and SECRET not in str(x), repr(x)
assert records, "no log records captured; the check would prove nothing"
for line in records:
    assert SECRET not in line, "a header value reached the logs: " + line
assert any("response" in line for line in records), "trace logs carried no body; the trace paths were not exercised"

# At trace level no body that may carry a secret reaches the logs: not a body whose media type is
# not JSON (a form-encoded token request, a form-encoded answer), not the JSON answer to a
# form-encoded request, and not a JSON body of a call with sensitive_body set. Their lengths are
# logged instead. Other JSON bodies still are.
del records[:]
BODY_SECRET = "secret-body-value"
with Server(lambda n: 200, ("access_token=%s&token_type=bearer" % BODY_SECRET).encode(),
            lambda n: [("Content-Type", "application/x-www-form-urlencoded")]) as form_answer, \
     Server(lambda n: 200, ("token " + BODY_SECRET).encode(), lambda n: [("Content-Type", "text/plain")]) as text_answer, \
     Server(lambda n: 200, ("token " + BODY_SECRET).encode()) as untyped_answer, \
     Server(lambda n: 200, ('{"access_token":"%s"}' % BODY_SECRET).encode(), lambda n: [("Content-Type", "application/json")]) as json_secret, \
     Server(lambda n: 200, ('{"payload":"%s"}' % BODY_SECRET).encode(), lambda n: [("Content-Type", "application/jose+json")]) as jose_answer, \
     Server(lambda n: 200, ('{"d":"%s"}' % BODY_SECRET).encode(), lambda n: [("Content-Type", "application/jwk+json")]) as jwk_answer, \
     Server(lambda n: 200, ('{"keys":[{"d":"%s"}]}' % BODY_SECRET).encode(), lambda n: [("Content-Type", "application/jwk-set+json")]) as jwk_set_answer, \
     Server(lambda n: 200, b'{"visible":"json-response"}', lambda n: [("Content-Type", "application/json; charset=utf-8")]) as json_plain:
    a = Adapter(client())
    form = ("grant_type=client_credentials&client_secret=" + BODY_SECRET).encode()
    form_type = "application/x-www-form-urlencoded; charset=utf-8"
    a.do_post_response(json_secret.url, form, lambda b: b, content_type=form_type)
    a.do_mutation("PUT", json_secret.url, form, content_type=form_type)
    a.do_get(form_answer.url, lambda b: b)
    a.do_get(text_answer.url, lambda b: b)
    a.do_get(untyped_answer.url, lambda b: b)
    # JOSE and JWK JSON carry tokens and keys: not logged.
    a.do_get(jose_answer.url, lambda b: b)
    a.do_get(jwk_answer.url, lambda b: b)
    a.do_get(jwk_set_answer.url, lambda b: b)
    a.do_post_response(json_secret.url, ('{"token":"%s"}' % BODY_SECRET).encode(), lambda b: b, sensitive_body=True)
    a.do_get(json_secret.url, lambda b: b, sensitive_body=True)
    a.do_mutation("PUT", json_secret.url, ('{"token":"%s"}' % BODY_SECRET).encode(), sensitive_body=True)
    # A JSON call without sensitive_body still logs both bodies.
    a.do_post_response(json_plain.url, b'{"visible":"json-request"}', lambda b: b)
for line in records:
    assert BODY_SECRET not in line, "a sensitive body reached the trace log: " + line
withheld = sum("bytes, not logged>" in line for line in records)
# form POST and PUT: request and response each; three GETs; sensitive POST and PUT: two each;
# sensitive GET: one; the JOSE, JWK and JWK set GETs: one each.
assert withheld == 15, (withheld, records)
assert any("json-request" in line for line in records) and any("json-response" in line for line in records), \
    "a JSON call's bodies were not logged; the trace paths were not exercised"
print("ok")
`

// TestPythonHTTPClientHeadersAndErrors renders the real Python typed HTTP
// client and drives it against a local server (#1292): a header provider is
// called on every attempt (a rotated value reaches the retry), a per-call one
// replaces the client's, it cannot set Content-Type, Content-Length or Host,
// its values never reach the logs, 404 and 409 surface the status and body
// (409 a conflict), and a mutation's content type passes through.
func TestPythonHTTPClientHeadersAndErrors(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 on PATH; skipping typed HTTP client behaviour check")
	}
	if err := exec.Command(py, "-I", "-c", "import requests").Run(); err != nil {
		t.Skip("python3 has no requests module; skipping typed HTTP client behaviour check")
	}
	data := map[string]any{"PythonPackageBase": "stubbase"}
	files := map[string]string{
		"stubbase/__init__.py":                            "",
		"stubbase/types/__init__.py":                      "",
		"stubbase/types/sys/__init__.py":                  "",
		"stubbase/types/sys/errors/__init__.py":           "",
		"stubbase/types/sys/errors/exceptions.py":         renderPyTemplate(t, "python/types", "exceptions.py.tmpl", data),
		"stubbase/types/sys/httpclient/__init__.py":       "",
		"stubbase/types/sys/httpclient/httpclient_pb2.py": pyHTTPClientPb2Stub,
		"stubbase/types/sys/errors/errors_pb2.py":         pyErrorsPb2Stub,
		"stubbase/chassis/__init__.py":                    "",
		"stubbase/chassis/httpclient/__init__.py":         renderPyTemplate(t, "python/chassis/httpclient", "__init__.py.tmpl", data),
		"stubbase/chassis/httpclient/exceptions.py":       renderPyTemplate(t, "python/chassis/httpclient", "exceptions.py.tmpl", data),
		"stubbase/chassis/httpclient/typed_client.py":     renderPyTemplate(t, "python/chassis/httpclient", "typed_client.py.tmpl", data),
		"stubbase/chassis/httpclient/adapter.py":          renderPyTemplate(t, "python/chassis/httpclient", "adapter.py.tmpl", data),
		"stubbase/utils/__init__.py":                      pyUtilsFile(t, "__init__.py"),
		"stubbase/utils/utils.py":                         pyUtilsFile(t, "utils.py"),
		"stubbase/utils/validation.py":                    pyUtilsFile(t, "validation.py"),
		"driver.py":                                       pyHTTPClientHeadersDriver,
	}
	dir := t.TempDir()
	// The redirect check's HTTPS server and the client's trust root.
	cert, key := selfSignedLoopbackCert(t)
	files["tls/cert.pem"], files["tls/key.pem"] = cert, key
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, py, "-I", filepath.Join(dir, "driver.py"), dir).CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("driver did not finish within 60s:\n%s", out)
	}
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("driver failed: %v\n%s", err, out)
	}
}

// selfSignedLoopbackCert returns a PEM certificate for 127.0.0.1 and
// localhost, its own issuer, and its PEM private key.
func selfSignedLoopbackCert(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

// The generated errors_pb2 and httpclient_pb2 modules, reduced to the fields
// the client reads: the driver needs no protoc.
const pyErrorsPb2Stub = `class Error:
    def __init__(self, code=0, message=""):
        self.code = code
        self.message = message
        self.details = []
`

const pyHTTPClientPb2Stub = `class RetryConfig:
    def __init__(self, max_retries=0, initial_backoff_ms=0, max_backoff_ms=0, backoff_multiplier=0.0, retryable_status_codes=()):
        self.max_retries = max_retries
        self.initial_backoff_ms = initial_backoff_ms
        self.max_backoff_ms = max_backoff_ms
        self.backoff_multiplier = backoff_multiplier
        self.retryable_status_codes = list(retryable_status_codes)


class X509Cert:
    """sys/x509.proto's X509Cert (in x509_pb2 when generated), reduced to base64."""

    def __init__(self, base64=""):
        self.base64 = base64


class HttpClientConfig:
    def __init__(self, retry_config=None, timeout_seconds=0, root_certs=(), client_cert=None, pub_default_certs=False):
        self.retry_config = retry_config
        self.timeout_seconds = timeout_seconds
        self.client_cert = client_cert
        self.root_certs = list(root_certs)
        self.pub_default_certs = pub_default_certs

    def HasField(self, name):
        return getattr(self, name) is not None
`

// pyUtilsFile returns the named file of the generated utils package (the
// typed client decodes X509Cert.base64 with its decode_base64), as
// generatePythonUtils writes it.
func pyUtilsFile(t *testing.T, name string) string {
	t.Helper()
	out := t.TempDir()
	if err := generatePythonUtils(&tactype.Config{OutputDir: out}); err != nil {
		t.Fatalf("generatePythonUtils: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(out, "utils", name))
	if err != nil {
		t.Fatalf("read utils/%s: %v", name, err)
	}
	return string(b)
}

func renderPyTemplate(t *testing.T, subdir, name string, data any) string {
	t.Helper()
	src, err := tmplutil.LoadTemplate(subdir, name)
	if err != nil {
		t.Fatalf("load %s/%s: %v", subdir, name, err)
	}
	tmpl, err := template.New(name).Funcs(header.Funcs()).Parse(src)
	if err != nil {
		t.Fatalf("parse %s/%s: %v", subdir, name, err)
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		t.Fatalf("execute %s/%s: %v", subdir, name, err)
	}
	return out.String()
}
