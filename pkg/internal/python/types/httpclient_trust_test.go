// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tacplus-dev/tacplus/pkg/internal/common/trusttestpki"
)

// pyHTTPClientTrustDriver drives the rendered TypedClient against local HTTPS
// servers. CA B, which signs server B, is put in every default store the
// client could read: certifi, REQUESTS_CA_BUNDLE, CURL_CA_BUNDLE and
// SSL_CERT_FILE. certifi.where is replaced before requests is imported, as
// requests binds it then.
const pyHTTPClientTrustDriver = `import base64, http.server, os, ssl, sys, threading
d = sys.argv[1]
TLS = os.path.join(d, "tls")
CA_B = os.path.join(TLS, "ca_b.pem")
for name in ("REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE", "SSL_CERT_FILE"):
    os.environ[name] = CA_B
# No proxy from the environment: the proxy check below sets its own.
for name in ("HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy"):
    os.environ.pop(name, None)
import certifi
certifi.where = lambda: CA_B
import requests
sys.path.insert(0, d)
from stubbase.types.sys.httpclient import httpclient_pb2
from stubbase.types.sys.errors.exceptions import ProtoError, CODE_INVALID_ARGUMENT
from stubbase.chassis.httpclient import TypedClient, HttpStatusError, load_pub_default_certs


def pem(name):
    with open(os.path.join(TLS, name)) as f:
        return f.read()


class Server:
    """A local server answering "ok", over TLS with the named certificate when name is set.
    With client_ca it requires a client certificate from CA A and answers its common name."""

    def __init__(self, name=None, status=200, headers=(), client_ca=False):
        class Handler(http.server.BaseHTTPRequestHandler):
            def handle_one(self):
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                body = b"ok"
                if client_ca:
                    body = dict(x[0] for x in self.connection.getpeercert()["subject"])["commonName"].encode()
                self.send_response(status)
                for k, v in headers:
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            do_GET = do_POST = do_PUT = handle_one

            def log_message(self, *args):
                pass

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        scheme = "http"
        if name:
            ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            ctx.load_cert_chain(os.path.join(TLS, name + ".pem"), os.path.join(TLS, name + ".key"))
            if client_ca:
                ctx.verify_mode = ssl.CERT_REQUIRED
                ctx.load_verify_locations(os.path.join(TLS, "ca_a.pem"))
            self.httpd.socket = ctx.wrap_socket(self.httpd.socket, server_side=True)
            scheme = "https"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.url = "%s://127.0.0.1:%d/" % (scheme, self.httpd.server_address[1])

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        self.httpd.shutdown()


def make_config(*roots):
    entries = [httpclient_pb2.X509Cert(base64=base64.b64encode(r.encode()).decode()) for r in roots]
    retry = httpclient_pb2.RetryConfig(max_retries=0, initial_backoff_ms=1, max_backoff_ms=1, backoff_multiplier=1.0)
    return httpclient_pb2.HttpClientConfig(retry_config=retry, timeout_seconds=5, root_certs=entries)


def client(*roots):
    return TypedClient(make_config(*roots))


def pub_client(*roots):
    return TypedClient(load_pub_default_certs(make_config(*roots)))


def verify_failure(e):
    """The text of a failure and its causes."""
    return repr(e) + repr(getattr(e, "__cause__", None))


def unknown_issuer(e):
    """The failure is the server's certificate from an issuer the client does not trust."""
    text = verify_failure(e)
    return "CERTIFICATE_VERIFY_FAILED" in text and "unable to get local issuer certificate" in text


observed = open(os.path.join(d, "observed.txt"), "w")


def failure(call):
    try:
        call()
    except ProtoError as e:
        return e
    raise AssertionError("call did not fail")


raw = lambda b: b

with Server("server_b") as b:
    # The control: requests on its own trusts server B, so the checks below test the TypedClient.
    assert requests.get(b.url, timeout=5).status_code == 200, "the default stores do not trust CA B"

    # A CA in the default stores but not in root_certs is refused, as from an unknown issuer.
    e = failure(lambda: client(pem("ca_a.pem")).do_get(b.url, raw))
    assert not isinstance(e, HttpStatusError) and e.error.code != CODE_INVALID_ARGUMENT, repr(e)
    assert unknown_issuer(e), "server B: want an unknown-issuer failure, got " + repr(e) + repr(e.__cause__)

    # load_pub_default_certs on this client target trusts the OS trust store, read through
    # SSL_CERT_FILE (CA B) end to end: server B is accepted, beside root_certs or alone. The
    # trust is the client's SSL context: certifi (here CA B too) is never loaded into it.
    for name, c in [("pub alone", pub_client()), ("pub with CA A", pub_client(pem("ca_a.pem")))]:
        assert c.do_get(b.url, raw) == b"ok", name
        assert c.get_session().get(b.url, timeout=5).status_code == 200, name + ", session"
    os.environ["SSL_CERT_FILE"] = os.path.join(TLS, "ca_c.pem")
    try:
        e = failure(lambda: pub_client(pem("ca_a.pem")).do_get(b.url, raw))
        assert unknown_issuer(e), "pub, SSL_CERT_FILE without CA B: want an unknown-issuer failure, got " + repr(e)
    finally:
        os.environ["SSL_CERT_FILE"] = CA_B

    # The session itself, as get_session() hands it out, trusts only root_certs too: neither
    # REQUESTS_CA_BUNDLE nor a caller's verify=True reaches certifi or the system store.
    pinned = client(pem("ca_a.pem"))
    for name, call in [("session", lambda: pinned.get_session().get(b.url, timeout=5)),
                       ("session verify=True", lambda: pinned.get_session().get(b.url, timeout=5, verify=True))]:
        try:
            call()
            raise AssertionError(name + " trusted server B")
        except requests.exceptions.SSLError:
            pass
    # A redirect the client follows to server B is refused as well.
    with Server(status=307, headers=[("Location", b.url)]) as redirect:
        e = failure(lambda: pinned.do_get(redirect.url, raw))
        assert not isinstance(e, HttpStatusError) and e.error.code != CODE_INVALID_ARGUMENT, repr(e)
        assert unknown_issuer(e), "a redirect to server B: want an unknown-issuer failure, got " + repr(e)
    # So is server B as the https:// proxy of an http:// request: the proxy hop is verified
    # against root_certs too, not REQUESTS_CA_BUNDLE or certifi.
    # The positive control: a client that trusts CA B reaches the target through server B as its
    # https:// proxy (server B answers the forwarded request), so the refusals below are the
    # proxy hop's verification, not a proxy that never answers or a name that does not resolve.
    os.environ["HTTP_PROXY"] = os.environ["http_proxy"] = b.url
    try:
        assert client(pem("ca_b.pem")).do_get("http://trust-test.invalid/", raw) == b"ok", "the proxy control"
        e = failure(lambda: pinned.do_get("http://trust-test.invalid/", raw))
        assert not isinstance(e, HttpStatusError) and e.error.code != CODE_INVALID_ARGUMENT, repr(e)
        assert unknown_issuer(e), "server B as the proxy: want an unknown-issuer failure, got " + repr(e)
        for verify in (None, True):
            try:
                pinned.get_session().get("http://trust-test.invalid/", timeout=5, verify=verify)
                raise AssertionError("an https:// proxy from CA B was trusted, verify=%r" % verify)
            except (requests.exceptions.SSLError, requests.exceptions.ProxyError) as err:
                assert unknown_issuer(err), "session, server B as the proxy, verify=%r: want an unknown-issuer failure, got %r" % (verify, err)
    finally:
        del os.environ["HTTP_PROXY"], os.environ["http_proxy"]

# certifi is never used: a client of root_certs alone, after its requests, holds exactly its
# one root, and still verifies with requests' certifi path made unusable.
with Server("server_a") as a:
    pinned = client(pem("ca_a.pem"))
    import requests.adapters, requests.certs
    saved = (requests.adapters.DEFAULT_CA_BUNDLE_PATH, certifi.where)
    requests.adapters.DEFAULT_CA_BUNDLE_PATH = os.path.join(d, "no-such-bundle.pem")
    certifi.where = lambda: os.path.join(d, "no-such-bundle.pem")
    try:
        assert pinned.do_get(a.url, raw) == b"ok", "server A with certifi unusable"
        assert pinned.get_session().get(a.url, timeout=5, verify=True).status_code == 200, "session verify=True with certifi unusable"
    finally:
        requests.adapters.DEFAULT_CA_BUNDLE_PATH, certifi.where = saved
    assert pinned._ssl_context.cert_store_stats()["x509_ca"] == 1, pinned._ssl_context.cert_store_stats()

    # X509Cert.base64 is base64url, as sys/x509.proto specifies (unpadded here), or standard
    # base64. The leading comment's bytes encode to "-" and "_", which standard decoding drops.
    prefix = b"#\xfb\xff\n"
    url_entry = base64.urlsafe_b64encode(prefix + pem("ca_a.pem").encode()).decode().rstrip("=")
    assert "-" in url_entry or "_" in url_entry, url_entry[:8]
    url_client = TypedClient(httpclient_pb2.HttpClientConfig(timeout_seconds=5, root_certs=[httpclient_pb2.X509Cert(base64=url_entry)]))
    assert url_client.do_get(a.url, raw) == b"ok", "a base64url root_certs entry"


# So is the client certificate's. The client presents it on every connection, from the one SSL
# context all its pools share: concurrent calls included, and a request's own cert, which
# urllib3 would load into that shared context for every later connection, is refused.
class Pair:
    def __init__(self, cert, key):
        self.cert, self.key = httpclient_pb2.X509Cert(base64=cert), httpclient_pb2.X509Cert(base64=key)
cert_pem, key_pem = prefix + pem("client_1.pem").encode(), prefix + pem("client_1.key").encode()
mtls = TypedClient(httpclient_pb2.HttpClientConfig(
    timeout_seconds=5, root_certs=[httpclient_pb2.X509Cert(base64=url_entry)],
    client_cert=Pair(base64.urlsafe_b64encode(cert_pem).decode().rstrip("="), base64.urlsafe_b64encode(key_pem).decode())))
with Server("server_a", client_ca=True) as m:
    assert mtls.do_get(m.url, raw) == b"trust-test-client-1", "client_cert from a base64url entry"
    try:
        mtls.get_session().get(m.url, timeout=5, cert=(os.path.join(TLS, "client_2.pem"), os.path.join(TLS, "client_2.key")))
        raise AssertionError("a request's own cert was accepted")
    except ValueError:
        pass
    results = []
    threads = [threading.Thread(target=lambda: results.append(mtls.do_get(m.url, raw))) for _ in range(16)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    assert results == [b"trust-test-client-1"] * 16, results
    assert mtls.do_get(m.url, raw) == b"trust-test-client-1", "after a refused request cert"

# A client that trusts no root is a configuration error: it fails construction
# with INVALID_ARGUMENT.
for config in (None, httpclient_pb2.HttpClientConfig()):
    try:
        TypedClient(config)
        raise AssertionError("a client with no root_certs was built")
    except ProtoError as e:
        assert e.error.code == CODE_INVALID_ARGUMENT and "root_certs" in str(e), repr(e)

with Server("server_a") as a:
    # The configured CA is accepted, every certificate of an entry included.
    for name, roots in [("CA A", [pem("ca_a.pem")]),
                        ("CA A, second entry", [pem("ca_c.pem"), pem("ca_a.pem")]),
                        ("CA A, second in one entry", [pem("ca_c.pem") + pem("ca_a.pem")]),
                        # A system bundle's comment lines need not be ASCII.
                        ("CA A, bundle with comments", ["# Issuer: CN=Főtanúsítvány\n" + pem("ca_c.pem") + "# TÜBİTAK\n" + pem("ca_a.pem")])]:
        assert client(*roots).do_get(a.url, raw) == b"ok", name

# An entry with no certificate, or a truncated block after a valid one, fails construction.
for entry in ("not a certificate\n", pem("ca_a.pem") + "-----BEGIN CERTIFICATE-----\nMIIB\n"):
    try:
        client(entry)
        raise AssertionError("an invalid entry was accepted: " + entry[-40:])
    except ProtoError as e:
        assert e.error.code == CODE_INVALID_ARGUMENT, repr(e)

# The mounted adapter keeps requests' default pool and retry settings: nothing configured one
# before it, and the client retries in its own loop, so urllib3 must not retry beneath it.
default_adapter = requests.adapters.HTTPAdapter()
for scheme in ("https://", "http://"):
    adapter = client(pem("ca_a.pem")).get_session().get_adapter(scheme + "trust-test.invalid/")
    assert type(adapter).__name__ == "_TrustAdapter", (scheme, type(adapter))
    for attr in ("_pool_connections", "_pool_maxsize", "_pool_block"):
        assert getattr(adapter, attr) == getattr(default_adapter, attr), (scheme, attr, getattr(adapter, attr))
    got, want = adapter.max_retries, default_adapter.max_retries
    assert (got.total, got.connect, got.read, got.redirect) == (want.total, want.connect, want.read, want.redirect) and got.total == 0, (scheme, got)


def env(**values):
    """Sets environment variables (None unsets one) and returns a function restoring them."""
    saved = {k: os.environ.get(k) for k in values}
    for k, v in values.items():
        if v is None:
            os.environ.pop(k, None)
        else:
            os.environ[k] = v
    def restore():
        for k, v in saved.items():
            if v is None:
                os.environ.pop(k, None)
            else:
                os.environ[k] = v
    return restore


# A final trust that is empty fails construction (D7): load_pub_default_certs with no root_certs
# and an OS trust store with no root, here no default CA file and certificate directories holding
# no file OpenSSL would read (an unhashed CA among them).
missing = os.path.join(d, "no-such-store.pem")
empty_dir, unhashed_dir, capath_dir = (os.path.join(TLS, n) for n in ("empty-dir", "unhashed-dir", "capath-dir"))
for name, cert_dir in [("empty", empty_dir), ("unhashed CA only", empty_dir + os.pathsep + unhashed_dir)]:
    restore = env(SSL_CERT_FILE=missing, SSL_CERT_DIR=cert_dir)
    try:
        TypedClient(load_pub_default_certs(make_config()))
        raise AssertionError("pub, %s OS store: a client that trusts no root was built" % name)
    except ProtoError as e:
        assert e.error.code == CODE_INVALID_ARGUMENT and "OS trust store" in str(e), (name, repr(e))
    finally:
        restore()
# A store whose roots are only in a certificate directory is not empty: OpenSSL reads them lazily,
# by subject hash, so the context counts none, and the handshake finds CA B there.
restore = env(SSL_CERT_FILE=missing, SSL_CERT_DIR=empty_dir + os.pathsep + capath_dir)
try:
    capath_client = TypedClient(load_pub_default_certs(make_config()))
    assert capath_client._ssl_context.cert_store_stats()["x509"] == 0, capath_client._ssl_context.cert_store_stats()
    with Server("server_b") as b:
        assert capath_client.do_get(b.url, raw) == b"ok", "pub, a capath-only OS store"
finally:
    restore()

# An intermediate CA, or the server's own leaf, as the only root (deviation 11): Python needs a
# chain to a self-signed root (no VERIFY_X509_PARTIAL_CHAIN), so both are refused; the chain's
# self-signed root is accepted.
with Server("server_i") as s:
    assert client(pem("chain_root.pem")).do_get(s.url, raw) == b"ok", "the chain's root"
    for name, anchor in [("intermediate", "chain_int.pem"), ("leaf", "server_i_leaf.pem")]:
        e = failure(lambda: client(pem(anchor)).do_get(s.url, raw))
        text = verify_failure(e)
        assert not isinstance(e, HttpStatusError) and e.error.code != CODE_INVALID_ARGUMENT, (name, repr(e))
        assert "CERTIFICATE_VERIFY_FAILED" in text and ("unable to get issuer certificate" in text
            or "unable to get local issuer certificate" in text), (name, text)
        reason = "unable to get local issuer certificate" if "unable to get local issuer certificate" in text else "unable to get issuer certificate"
        observed.write("python %s as the only root: refused, %s\n" % (name, reason))
observed.close()
print("ok")
`

// TestPythonHTTPClientTrustsOnlyRootCerts renders the real Python typed HTTP
// client and drives it against local HTTPS servers (tacplus#1300): it trusts
// exactly root_certs, never certifi, the system store or requests' CA bundle
// variables, its session and followed redirects included; it loads every
// certificate of an entry; with no root_certs it fails construction; and with
// load_pub_default_certs it also trusts the OS trust store, read end to end
// through SSL_CERT_FILE, without ever loading certifi. X509Cert.base64 may be
// base64url, for root_certs and client_cert alike. A final trust that is empty
// fails construction (an OS trust store with no root), while one whose roots
// are only in a hashed certificate directory, which OpenSSL reads lazily, does
// not. The proxy hop is verified (with a positive control), the mounted adapter
// keeps requests' default pool and retry settings, and an intermediate or leaf
// as the only root is refused.
func TestPythonHTTPClientTrustsOnlyRootCerts(t *testing.T) {
	py, err := exec.LookPath("python3")
	trusttestpki.RequireTool(t, err == nil, "python3")
	trusttestpki.RequireTool(t, exec.Command(py, "-I", "-c", "import requests, certifi").Run() == nil, "python3 requests and certifi modules")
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
		"driver.py":                                       pyHTTPClientTrustDriver,
	}
	pki := trusttestpki.Generate(t)
	for name, content := range pki {
		files["tls/"+name] = content
	}
	// OS trust store stand-ins: a certificate directory holding CA B under its subject hash,
	// one holding it unhashed (which OpenSSL never reads), and an empty one.
	files["tls/unhashed-dir/ca_b.pem"] = pki["ca_b.pem"]
	files["tls/empty-dir/.keep"] = ""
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
	hashed := filepath.Join(dir, "tls", "capath-dir", trusttestpki.SubjectHash(t, filepath.Join(dir, "tls", "ca_b.pem"))+".0")
	if err := os.MkdirAll(filepath.Dir(hashed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hashed, []byte(pki["ca_b.pem"]), 0o644); err != nil {
		t.Fatal(err)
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
	if observed, err := os.ReadFile(filepath.Join(dir, "observed.txt")); err == nil {
		t.Logf("observed:\n%s", observed)
	}
}
