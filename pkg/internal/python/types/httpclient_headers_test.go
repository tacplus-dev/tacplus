// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/header"
	"github.com/tacplus-dev/tacplus/pkg/internal/common/tmplutil"
)

// pyHTTPClientHeadersDriver drives the rendered TypedClient and Adapter
// against a local server that records every request.
const pyHTTPClientHeadersDriver = `import http.server, logging, sys, threading
sys.path.insert(0, sys.argv[1])
from stubbase.types.sys.httpclient import httpclient_pb2
from stubbase.types.sys.errors.exceptions import ProtoError, CODE_UNAUTHENTICATED, CODE_NOT_FOUND, CODE_ALREADY_EXISTS, CODE_INVALID_ARGUMENT, CODE_INTERNAL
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


def client(provider=None):
    retry = httpclient_pb2.RetryConfig(max_retries=3, initial_backoff_ms=1, max_backoff_ms=5,
                                       backoff_multiplier=2.0, retryable_status_codes=[401, 503])
    return TypedClient(httpclient_pb2.HttpClientConfig(retry_config=retry), header_provider=provider)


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

# A value requests refuses (a token read with its newline) fails the call without the value in the error.
with Server(lambda n: 200) as s:
    e = failure(lambda: Adapter(client(lambda: {"Authorization": "Bearer secret-token-value\n"})).do_get(s.url, lambda b: b))
    assert "secret-token-value" not in str(e) and e.__cause__ is None and e.__context__ is None, (str(e), e.__context__)
    assert s.seen == [], s.seen

# A header name that is neither str nor bytes fails the call with a ProtoError.
with Server(lambda n: 200) as s:
    e = failure(lambda: Adapter(client(lambda: {7: "secret-token-value"})).do_get(s.url, lambda b: b))
    assert e.error.code == CODE_INTERNAL and "secret-token-value" not in str(e), e
    assert s.seen == [], s.seen

# A bytes header name is filtered like a str one.
with Server(lambda n: 200) as s:
    Adapter(client(lambda: {b"Host": "evil.example", "Authorization": "Bearer t"})).do_get(s.url, lambda b: b)
    assert s.seen[0]["host"] == s.host, s.seen

# On a redirect to another host, requests does not send Authorization there.
with Server(lambda n: 200, b"ok") as elsewhere:
    class Redirect(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(302)
            self.send_header("Location", elsewhere.url.replace("127.0.0.1", "localhost"))
            self.send_header("Content-Length", "0")
            self.end_headers()
        def log_message(self, *args):
            pass
    origin = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Redirect)
    threading.Thread(target=origin.serve_forever, daemon=True).start()
    try:
        url = "http://127.0.0.1:%d/" % origin.server_address[1]
        assert Adapter(client(lambda: {"Authorization": "Bearer secret-token-value"})).do_get(url, lambda b: b) == b"ok"
        assert [r["authorization"] for r in elsewhere.seen] == [None], elsewhere.seen
    finally:
        origin.shutdown()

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
            lambda n: [("Set-Cookie", "session=" + SECRET)]) as s:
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
		"driver.py":                                       pyHTTPClientHeadersDriver,
	}
	dir := t.TempDir()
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


class HttpClientConfig:
    def __init__(self, retry_config=None, timeout_seconds=0):
        self.retry_config = retry_config
        self.timeout_seconds = timeout_seconds
        self.client_cert = None
        self.root_certs = []

    def HasField(self, name):
        return getattr(self, name) is not None
`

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
