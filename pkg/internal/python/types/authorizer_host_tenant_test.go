// Copyright (c) 2026 Jody Scott
// SPDX-License-Identifier: Apache-2.0

package types

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	commonspiffe "github.com/tacplus-dev/tacplus/pkg/internal/common/spiffe"
	"github.com/tacplus-dev/tacplus/templates"
)

// pyAuthorizerHarness renders the real generated authorizer and spiffe
// helpers into a throw-away package with stubbed token/jwk/grants/exceptions
// seams; it returns the interpreter and the package root.
func pyAuthorizerHarness(t *testing.T) (string, string) {
	t.Helper()
	py := ""
	for _, name := range []string{"python3", "python"} {
		if p, err := exec.LookPath(name); err == nil {
			py = p
			break
		}
	}
	if py == "" {
		t.Skip("no python interpreter found; skipping behavioral check")
	}

	root := t.TempDir()
	render := func(tmplPath, dest string, data any) {
		t.Helper()
		src, err := templates.FS.ReadFile(tmplPath)
		if err != nil {
			t.Fatalf("read %s: %v", tmplPath, err)
		}
		tpl, err := template.New(tmplPath).Parse(string(src))
		if err != nil {
			t.Fatalf("parse %s: %v", tmplPath, err)
		}
		var buf bytes.Buffer
		if err := tpl.Execute(&buf, data); err != nil {
			t.Fatalf("render %s: %v", tmplPath, err)
		}
		write(t, filepath.Join(root, dest), buf.String())
	}
	data := map[string]any{
		"ServiceLabel":      "demo",
		"AcceptedAudiences": []string{"demo"},
		"PythonPackageBase": "pb",
		"Spiffe":            commonspiffe.TemplateData(),
	}
	for _, d := range []string{"pb", "pb/chassis", "pb/chassis/token", "pb/chassis/jwk", "pb/types", "pb/types/sys", "pb/types/sys/errors", "pb/grants"} {
		write(t, filepath.Join(root, d, "__init__.py"), "")
	}
	render("python/chassis/spiffe/spiffe.py.tmpl", "pb/chassis/spiffe.py", data)
	render("python/chassis/grpcserver/spiffe.py.tmpl", "pb/chassis/grpcserver/spiffe.py", data)
	render("python/chassis/grpcserver/authorizer.py.tmpl", "pb/chassis/grpcserver/authorizer.py", data)
	write(t, filepath.Join(root, "pb/chassis/grpcserver/__init__.py"), "")
	write(t, filepath.Join(root, "pb/chassis/token/__init__.py"), `
import json
class TokenWrapper:
    """Stub: a token string is a JSON claim set; signature checks are the stub's no-ops."""
    def __init__(self, c): self.c = c
    @classmethod
    def parse(cls, s): return cls(json.loads(s))
    def get_kid(self): return "k"
    def verify(self, jwk): pass
    def get_token_use(self): return ""
    def get_custom_field(self, n): return ""
    def get_audience(self): return self.c["aud"]
    def get_namespace(self): return self.c.get("ns", "")
    def get_subject(self): return self.c["sub"]
    def get_tid(self): return self.c.get("tid", "")
    def get_service_entitlements(self): return self.c.get("entitlements")
    def get_sub_type(self): return self.c.get("st", "service")
    def service_path(self): return self.c["sub"]
    def get_act(self): return ""
`)
	write(t, filepath.Join(root, "pb/chassis/jwk/__init__.py"), "class ImmutableJwk: pass\n")
	write(t, filepath.Join(root, "pb/grants/__init__.py"), "def normalize(x): return x\n")
	write(t, filepath.Join(root, "pb/types/sys/errors/exceptions.py"), `
class ProtoError(Exception):
    def __init__(self, code, message):
        super().__init__(message); self.code = code
def permission_denied(m): return ProtoError("PERMISSION_DENIED", m)
def unauthenticated(m): return ProtoError("UNAUTHENTICATED", m)
`)

	return py, root
}

// A tenant-owned instance (own namespace /tenants/beta) must refuse another
// tenant's caller at the door, on an RPC with no target_namespace_field: a
// token's aud is the service name, which every tenant's instance accepts.
//
// Python has no generated-code test runner, so this renders the REAL generated
// authorizer.py and the real generated spiffe helpers into a throw-away
// package, stubs only the token/jwk/grants/exceptions seams (no signing), and
// drives Authorizer.authorize/authenticate under the system interpreter.
func TestPythonAuthorizerRefusesOtherTenantAtTenantOwnedDoor(t *testing.T) {
	py, root := pyAuthorizerHarness(t)
	script := `
import json, sys
sys.path.insert(0, sys.argv[1])
from pb.chassis.grpcserver.authorizer import Authorizer
from pb.types.sys.errors.exceptions import ProtoError

class Jwks:
    def get(self, kid): return object()
    def close(self): pass

def make(host):
    a = Authorizer()
    a._jwk_cache = Jwks()
    a.set_method_auth("demo.Demo/Do", ["caller-svc"])
    if host is not None:
        a.set_host_namespace(host)
    return a

def md(ns):
    return {"authorization": "Bearer " + json.dumps({"aud": "demo", "sub": "caller-svc", "ns": ns})}

def passes(a, ns):
    a.authorize(md(ns), "/demo.Demo/Do", None)
    a.authenticate(md(ns))

def denied(a, ns):
    for call in (lambda: a.authorize(md(ns), "/demo.Demo/Do", None), lambda: a.authenticate(md(ns))):
        try:
            call()
        except ProtoError as e:
            assert e.code == "PERMISSION_DENIED", e.code
        else:
            raise AssertionError("caller in %r must be denied" % ns)

beta = make("/tenants/beta")
for ns in ("/tenants/beta", "/system", "/system/us-east", "/"):
    passes(beta, ns)
for ns in ("/tenants/acme", "/tenants/beta2", "/tenants/beta/sub", "/users/u1"):
    denied(beta, ns)

# Shared instances and an unset host namespace admit every tenant, as before.
for host in (None, "", "/system", "/system/us-east", "/tenants", "/tenants/a/b"):
    passes(make(host), "/tenants/acme")
print("ok")
`
	mod := filepath.Join(t.TempDir(), "host_tenant_check.py")
	write(t, mod, script)
	out, err := exec.Command(py, "-I", mod, root).CombinedOutput()
	if err != nil {
		t.Fatalf("tenant-owned door check is broken under Python: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Issue #170: RPC_FLAG_ANY_TENANT opens the tenant-owned door for that rpc
// only ("any authenticated user of any tenant"); the default keeps it ("members
// of the target tenant only"). The token, audience and auth_services are still
// enforced on the opened rpc, and authenticate() (auth_any_user, stream open)
// honours it when told the method. Issue #258: it opens the door to other
// tenants' users only; another tenant's service or workload is refused on it
// too (S2S never crosses tenants).
func TestPythonAuthorizerAnyTenantOpensTheDoorForThatRpcOnly(t *testing.T) {
	py, root := pyAuthorizerHarness(t)
	script := `
import json, sys
sys.path.insert(0, sys.argv[1])
from pb.chassis.grpcserver.authorizer import Authorizer
from pb.types.sys.errors.exceptions import ProtoError

class Jwks:
    def get(self, kid): return object()
    def close(self): pass

a = Authorizer()
a._jwk_cache = Jwks()
a.set_method_auth("demo.Demo/Do", ["caller-svc"])
a.set_method_auth("demo.Demo/Open", ["caller-svc"])
a.set_method_any_tenant("demo.Demo/Open")
a.set_host_namespace("/tenants/beta")

def md(ns, aud="demo", sub="caller-svc", st="service"):
    return {"authorization": "Bearer " + json.dumps({"aud": aud, "sub": sub, "ns": ns, "st": st})}

def code(call):
    try:
        call()
    except ProtoError as e:
        return e.code
    return None

# Users of any tenant pass the opened door.
for ns in ("/tenants/acme/users/u1", "/tenants/beta", "/users/u1", "/system"):
    assert code(lambda: a.authenticate(md(ns, st="user"), None, "/demo.Demo/Open")) is None, ns
    assert code(lambda: a.authenticate(md(ns, st="user"), full_method="/demo.Demo/Open")) is None, ns
# Services: the instance's own tenant and /system only, ANY_TENANT or not.
for ns in ("/tenants/beta", "/system"):
    assert code(lambda: a.authorize(md(ns), "/demo.Demo/Open", None)) is None, ns
    assert code(lambda: a.authenticate(md(ns), None, "/demo.Demo/Open")) is None, ns
for st in ("service", "workload"):
    for ns in ("/tenants/acme", "/users/u1"):
        assert code(lambda: a.authorize(md(ns, st=st), "/demo.Demo/Open", None)) == "PERMISSION_DENIED", (st, ns)
        assert code(lambda: a.authenticate(md(ns, st=st), None, "/demo.Demo/Open")) == "PERMISSION_DENIED", (st, ns)

# The default door still stands on every other rpc, and without a method.
assert code(lambda: a.authenticate(md("/tenants/acme", st="user"), None, "/demo.Demo/Do")) == "PERMISSION_DENIED"
assert code(lambda: a.authenticate(md("/tenants/acme", st="user"))) == "PERMISSION_DENIED"
# A same-named rpc of another service is not opened.
a.set_method_auth("other.Demo/Open", ["caller-svc"])
assert code(lambda: a.authenticate(md("/tenants/acme", st="user"), None, "/other.Demo/Open")) == "PERMISSION_DENIED"

# Opening the door widens nothing else.
assert code(lambda: a.authenticate(md("/tenants/acme", aud="other", st="user"), None, "/demo.Demo/Open")) == "PERMISSION_DENIED"
assert code(lambda: a.authorize(md("/tenants/beta", sub="intruder"), "/demo.Demo/Open", None)) == "PERMISSION_DENIED"
assert code(lambda: a.authenticate(md("/tenants/acme", st="user"), "/tenants/zeta", "/demo.Demo/Open")) == "PERMISSION_DENIED"
print("ok")
`
	mod := filepath.Join(t.TempDir(), "any_tenant_check.py")
	write(t, mod, script)
	out, err := exec.Command(py, "-I", mod, root).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("RPC_FLAG_ANY_TENANT door check is broken under Python: %v\n%s", err, out)
	}
}

func TestPythonAuthorizerTenantExplicitGrant(t *testing.T) {
	py, root := pyAuthorizerHarness(t)
	mod := filepath.Join(root, "explicit_grant.py")
	write(t, mod, `
import json, sys
sys.path.insert(0, sys.argv[1])
from pb.chassis.grpcserver.authorizer import Authorizer
from pb.types.sys.errors.exceptions import ProtoError

a = Authorizer()
a.jwk_cache.get = lambda kid: object()
key, method = "demo.Demo/Write", "/demo.Demo/Write"
a.set_method_auth(key, ["caller-svc"])
a.set_method_tenant_explicit_grant(key)
for host in ("", "/system", "/tenants/acme"):
    a.set_host_namespace(host)
    for ns in ("/", "/tenants", "/system", "/products/books", "/tenants/beta",
               "/tenants/acme2", "/tenants/acme", "/tenants/acme/team"):
        for kind in ("user", "service", "workload"):
            for grant in ("", "DEMO_ANY", "DEMO_WRITE_ANY", "DEMO_DEMO_WRITE"):
                claims = {"aud": "demo", "sub": "caller-svc", "ns": ns, "st": kind,
                          "entitlements": {"grants": [grant]}}
                md = {"authorization": "Bearer " + json.dumps(claims)}
                allow = (host == "/tenants/acme" and ns in (host, host + "/team")
                         and grant == "DEMO_DEMO_WRITE")
                for call in (lambda: a.authorize(md, method), lambda: a.authenticate(md, full_method=method)):
                    try:
                        assert call() == kind
                    except ProtoError as e:
                        assert not allow and e.code == "PERMISSION_DENIED", (claims, host, e)
                    else:
                        assert allow, (claims, host)
`)
	if out, err := exec.Command(py, "-I", mod, root).CombinedOutput(); err != nil {
		t.Fatalf("tenant explicit grant: %v\n%s", err, out)
	}
}

// kernel#35: A recreated tenant's new instance must refuse the deleted
// incarnation's unexpired tokens on both reads and writes.
func TestPythonAuthorizerRefusesAnotherIncarnationsTid(t *testing.T) {
	py, root := pyAuthorizerHarness(t)
	mod := filepath.Join(root, "incarnation.py")
	write(t, mod, `
import json, sys
sys.path.insert(0, sys.argv[1])
from pb.chassis.grpcserver.authorizer import Authorizer
from pb.types.sys.errors.exceptions import ProtoError

tenant = "/tenants/beta"
service = "demo.DemoService/"

def instance(ns, subject):
    a = Authorizer()
    a.jwk_cache.get = lambda kid: object()
    a.set_host_namespace_from_token(json.dumps({"ns": ns, "sub": subject, "st": "service"}))
    for rpc in ("GetThing", "SetThing", "Visit", "GrantOnly"):
        a.set_method_auth(service + rpc, ["caller-svc"])
    a.set_method_any_tenant(service + "Visit")
    a.set_method_tenant_explicit_grant(service + "GrantOnly")
    return a

beta = instance(tenant, "spiffe://example.com/tenants/bbbbbbbb/services/demo")
shared = instance("/system", "spiffe://example.com/system/services/demo")
failures = []

def check(a, rpc, ns, tid, *, kind="service", stale=False):
    method = "/" + service + rpc
    def md(st):
        claims = {"aud": "demo", "ns": ns, "sub": "u1" if st == "user" else "caller-svc", "st": st,
                  "entitlements": {"grants": ["DEMO_DEMO_SERVICE_VISIT", "DEMO_DEMO_SERVICE_GRANT_ONLY"]}}
        if tid is not None:
            claims["tid"] = tid
        return {"authorization": "Bearer " + json.dumps(claims)}
    for door, call in (("authorize", lambda: a.authorize(md(kind), method)),
                       ("authenticate", lambda: a.authenticate(md("user"), full_method=method))):
        case = f"{door} {rpc} {ns} tid={tid}"
        try:
            call()
        except ProtoError as e:
            if not stale or e.code != "PERMISSION_DENIED" or "stale tenant incarnation:" not in str(e):
                failures.append(f"{case}: {e.code} {e}")
        else:
            if stale:
                failures.append(f"{case}: admitted stale token")

for rpc in ("GetThing", "SetThing"):
    check(beta, rpc, tenant, "aaaaaaaa", stale=True)
    check(beta, rpc, tenant, "bbbbbbbb")
    check(beta, rpc, tenant, None)
    check(shared, rpc, tenant, "aaaaaaaa")
    check(beta, rpc, "/system", None)
check(beta, "Visit", "/tenants/acme/users/u1", "cccccccc", kind="user")
check(beta, "Visit", tenant, "aaaaaaaa", kind="user", stale=True)
check(beta, "Visit", tenant + "/users/u1", "aaaaaaaa", kind="user", stale=True)
check(beta, "Visit", tenant + "/users/u1", "bbbbbbbb", kind="user")
check(beta, "GrantOnly", tenant, "aaaaaaaa", stale=True)
check(beta, "GrantOnly", tenant, "bbbbbbbb")
assert not failures, "\n" + "\n".join(failures)
`)
	if out, err := exec.Command(py, "-I", mod, root).CombinedOutput(); err != nil {
		t.Fatalf("tenant incarnation: %v\n%s", err, out)
	}
}
