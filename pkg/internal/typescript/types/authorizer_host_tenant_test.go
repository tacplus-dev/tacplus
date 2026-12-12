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

	"github.com/tacplus-dev/tacplus/templates"
)

// tsAuthorizerHarness renders the real generated Authorizer.ts into a
// throw-away tree with stubbed token/jwk/spiffe/grpc seams. It returns node,
// the tree root and a writer for further files (the check script).
func tsAuthorizerHarness(t *testing.T) (string, string, func(rel, body string)) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node found; skipping behavioral check")
	}
	if out, err := exec.Command(node, "--experimental-strip-types", "-e", "0").CombinedOutput(); err != nil {
		t.Skipf("node cannot strip types (%v: %s); skipping behavioral check", err, out)
	}

	src, err := templates.FS.ReadFile("typescript/chassis/grpcserver/Authorizer.ts.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := template.New("Authorizer.ts").Parse(string(src))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, map[string]any{
		"ServiceLabel":      "demo",
		"AcceptedAudiences": []string{"demo"},
	}); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("package.json", `{"type":"module"}`)
	put("chassis/grpcserver/Authorizer.ts", buf.String())
	put("chassis/token/index.js", `
export class TokenWrapper {
  constructor(c) { this.c = c; }
  static parse(s) { return new TokenWrapper(JSON.parse(s)); }
  getKid() { return 'k'; }
  async verify() {}
  getTokenUse() { return ''; }
  getCustomField() { return ''; }
  getAudience() { return this.c.aud; }
  getNamespace() { return this.c.ns ?? ''; }
  getTid() { return this.c.tid ?? ''; }
  getServiceEntitlements() { return this.c.entitlements; }
  getSubType() { return this.c.st ?? 'service'; }
  getAct() { return ''; }
  getSubject() { return this.c.sub; }
  servicePath() { return this.c.sub; }
}
`)
	put("chassis/jwk/index.js", "export class ImmutableJwk { static async create() { return new ImmutableJwk(); } }\n")
	put("chassis/spiffe/index.js", `
export function parseSpiffeId(value) {
  const uri = new URL(value);
  const [namespace, subjectPath] = uri.pathname.split('/services/');
  if (uri.protocol !== 'spiffe:' || !subjectPath) throw new Error('not a service id');
  return { trustDomain: uri.hostname, namespace, subjectPath, subjectKind: 'service',
           pathSegments: uri.pathname.slice(1).split('/') };
}
export function instanceTenant(value) {
  try {
    return /^\/tenants\/([0-9a-z]{8})$/.exec(parseSpiffeId(value).namespace)?.[1] ?? '';
  } catch {
    return '';
  }
}
export function isAtOrBelow(caller, target) {
  if (caller === target) return true;
  if (caller === '/') return target.startsWith('/');
  return target.startsWith(caller + '/');
}
`)
	put("types/sys/trace/index.js", "export const TraceRequestSchema = {};\n")
	put("types/sys/jwkview/index.js", "export const JwkViewResponseSchema = {};\n")
	put("grants/grants.js", "export function normalize(x) { return x; }\n")
	put("node_modules/@grpc/grpc-js/package.json", `{"name":"@grpc/grpc-js","type":"module","main":"index.js"}`)
	put("node_modules/@grpc/grpc-js/index.js", "export const status = { UNAUTHENTICATED: 16, PERMISSION_DENIED: 7 };\n")
	put("node_modules/@bufbuild/protobuf/package.json", `{"name":"@bufbuild/protobuf","type":"module","main":"index.js"}`)
	put("node_modules/@bufbuild/protobuf/index.js", "export const create = () => ({}); export const fromBinary = () => ({}); export const toBinary = () => new Uint8Array();\n")

	return node, root, put
}

// A tenant-owned instance (own namespace /tenants/beta) must refuse another
// tenant's caller at the door, on an RPC with no target_namespace_field: a
// token's aud is the service name, which every tenant's instance accepts.
//
// TypeScript has no generated-code test runner, so this renders the REAL
// generated Authorizer.ts into a throw-away tree, stubs only the
// token/jwk/spiffe/grpc seams (no signing), and drives authorize/authenticate
// under Node's built-in type stripping.
func TestTypeScriptAuthorizerRefusesOtherTenantAtTenantOwnedDoor(t *testing.T) {
	node, root, put := tsAuthorizerHarness(t)
	put("check.mjs", `
import { Authorizer } from './chassis/grpcserver/Authorizer.ts';

const PERMISSION_DENIED = 7;
const KEY = 'demo.Demo/Do';
const METHOD = '/demo.Demo/Do';

function make(host) {
  const a = new Authorizer();
  a.jwkCache().get = () => ({});
  a.setMethodAuth(KEY, ['caller-svc']);
  if (host !== undefined) a.setHostNamespace(host);
  return a;
}
const md = (ns) => ({ authorization: 'Bearer ' + JSON.stringify({ aud: 'demo', sub: 'caller-svc', ns }) });

async function run(call) {
  try { await call(); return null; } catch (e) { return e; }
}
async function passes(a, ns) {
  for (const call of [() => a.authorize(md(ns), METHOD, undefined), () => a.authenticate(md(ns))]) {
    const e = await run(call);
    if (e) throw new Error('caller in ' + ns + ' must pass: ' + e.message);
  }
}
async function denied(a, ns) {
  for (const call of [() => a.authorize(md(ns), METHOD, undefined), () => a.authenticate(md(ns))]) {
    const e = await run(call);
    if (!e) throw new Error('caller in ' + ns + ' must be denied');
    if (e.code !== PERMISSION_DENIED) throw new Error('caller in ' + ns + ': want PERMISSION_DENIED, got ' + e.code + ' ' + e.message);
  }
}

const beta = make('/tenants/beta');
for (const ns of ['/tenants/beta', '/system', '/system/us-east', '/']) await passes(beta, ns);
for (const ns of ['/tenants/acme', '/tenants/beta2', '/tenants/beta/sub', '/users/u1']) await denied(beta, ns);

// Shared instances and an unset host namespace admit every tenant, as before.
for (const host of [undefined, '', '/system', '/system/us-east', '/tenants', '/tenants/a/b']) {
  await passes(make(host), '/tenants/acme');
}
console.log('ok');
`)

	out, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", filepath.Join(root, "check.mjs")).CombinedOutput()
	if err != nil {
		t.Fatalf("tenant-owned door check is broken under TypeScript: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

// Issue #170: RPC_FLAG_ANY_TENANT opens the tenant-owned door for that rpc
// only ("any authenticated user of any tenant"); the default keeps it ("members
// of the target tenant only"). Token, audience and auth_services still hold on
// the opened rpc, and authenticate() honours it when told the method. Issue
// #258: it opens the door to other tenants' users only; another tenant's
// service or workload is refused on it too (S2S never crosses tenants).
func TestTypeScriptAuthorizerAnyTenantOpensTheDoorForThatRpcOnly(t *testing.T) {
	node, root, put := tsAuthorizerHarness(t)
	put("check.mjs", `
import { Authorizer } from './chassis/grpcserver/Authorizer.ts';

const a = new Authorizer();
a.jwkCache().get = () => ({});
a.setMethodAuth('demo.Demo/Do', ['caller-svc']);
a.setMethodAuth('demo.Demo/Open', ['caller-svc']);
a.setMethodAuth('other.Demo/Open', ['caller-svc']);
a.setMethodAnyTenant('demo.Demo/Open');
a.setHostNamespace('/tenants/beta');

const md = (ns, aud = 'demo', sub = 'caller-svc', st = 'service') => ({ authorization: 'Bearer ' + JSON.stringify({ aud, sub, ns, st }) });
const user = (ns, aud = 'demo') => md(ns, aud, 'caller-svc', 'user');
async function code(call) {
  try { await call(); return null; } catch (e) { return e.code ?? e.message; }
}
function expect(got, want, what) {
  if (got !== want) throw new Error(what + ': want ' + want + ', got ' + got);
}

for (const ns of ['/tenants/acme/users/u1', '/tenants/beta', '/users/u1', '/system']) {
  expect(await code(() => a.authenticate(user(ns), undefined, '/demo.Demo/Open')), null, 'authenticate Open user ' + ns);
}
for (const ns of ['/tenants/beta', '/system']) {
  expect(await code(() => a.authorize(md(ns), '/demo.Demo/Open', undefined)), null, 'authorize Open service ' + ns);
  expect(await code(() => a.authenticate(md(ns), undefined, '/demo.Demo/Open')), null, 'authenticate Open service ' + ns);
}
for (const st of ['service', 'workload']) {
  for (const ns of ['/tenants/acme', '/users/u1']) {
    expect(await code(() => a.authorize(md(ns, 'demo', 'caller-svc', st), '/demo.Demo/Open', undefined)), 7, 'S2S never crosses tenants: authorize ' + st + ' ' + ns);
    expect(await code(() => a.authenticate(md(ns, 'demo', 'caller-svc', st), undefined, '/demo.Demo/Open')), 7, 'S2S never crosses tenants: authenticate ' + st + ' ' + ns);
  }
}
expect(await code(() => a.authenticate(user('/tenants/acme'), undefined, '/demo.Demo/Do')), 7, 'default door on authenticate Do');
expect(await code(() => a.authenticate(user('/tenants/acme'))), 7, 'default door without a method');
expect(await code(() => a.authenticate(user('/tenants/acme'), undefined, '/other.Demo/Open')), 7, 'same-named rpc of another service');
expect(await code(() => a.authenticate(user('/tenants/acme', 'other'), undefined, '/demo.Demo/Open')), 7, 'audience still enforced');
expect(await code(() => a.authorize(md('/tenants/beta', 'demo', 'intruder'), '/demo.Demo/Open', undefined)), 7, 'auth_services still enforced');
expect(await code(() => a.authenticate(user('/tenants/acme'), '/tenants/zeta', '/demo.Demo/Open')), 7, 'target namespace still enforced');
console.log('ok');
`)
	out, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", filepath.Join(root, "check.mjs")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "ok") {
		t.Fatalf("RPC_FLAG_ANY_TENANT door check is broken under TypeScript: %v\n%s", err, out)
	}
}

func TestTypeScriptAuthorizerTenantExplicitGrant(t *testing.T) {
	node, root, put := tsAuthorizerHarness(t)
	put("check.mjs", `
import assert from 'node:assert/strict';
import { Authorizer } from './chassis/grpcserver/Authorizer.ts';

const a = new Authorizer();
a.jwkCache().get = () => ({});
const key = 'demo.Demo/Write', method = '/' + key;
a.setMethodAuth(key, ['caller-svc']);
a.setMethodTenantExplicitGrant(key);
for (const host of ['', '/system', '/tenants/acme']) {
  a.setHostNamespace(host);
  for (const ns of ['/', '/tenants', '/system', '/products/books', '/tenants/beta',
                    '/tenants/acme2', '/tenants/acme', '/tenants/acme/team']) {
    for (const st of ['user', 'service', 'workload']) {
      for (const grant of ['', 'DEMO_ANY', 'DEMO_WRITE_ANY', 'DEMO_DEMO_WRITE']) {
        const claims = { aud: 'demo', sub: 'caller-svc', ns, st, entitlements: {grants: [grant]} };
        const md = { authorization: 'Bearer ' + JSON.stringify(claims) };
        const allow = host === '/tenants/acme' && [host, host + '/team'].includes(ns) && grant === 'DEMO_DEMO_WRITE';
        for (const call of [() => a.authorize(md, method), () => a.authenticate(md, undefined, method)]) {
          if (allow) assert.equal(await call(), st);
          else await assert.rejects(call, {code: 7}, JSON.stringify({host, claims}));
        }
      }
    }
  }
}
`)
	if out, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", filepath.Join(root, "check.mjs")).CombinedOutput(); err != nil {
		t.Fatalf("tenant explicit grant: %v\n%s", err, out)
	}
}

// kernel#35: A recreated tenant's new instance must refuse the deleted
// incarnation's unexpired tokens on both reads and writes.
func TestTypeScriptAuthorizerRefusesAnotherIncarnationsTid(t *testing.T) {
	node, root, put := tsAuthorizerHarness(t)
	put("check.mjs", `
import assert from 'node:assert/strict';
import { Authorizer } from './chassis/grpcserver/Authorizer.ts';

const tenant = '/tenants/beta', service = 'demo.DemoService/';
function instance(ns, sub) {
  const a = new Authorizer();
  a.jwkCache().get = () => ({});
  a.setHostNamespaceFromToken(JSON.stringify({ns, sub, st: 'service'}));
  for (const rpc of ['GetThing', 'SetThing', 'Visit', 'GrantOnly']) {
    a.setMethodAuth(service + rpc, ['caller-svc']);
  }
  a.setMethodAnyTenant(service + 'Visit');
  a.setMethodTenantExplicitGrant(service + 'GrantOnly');
  return a;
}

const beta = instance(tenant, 'spiffe://example.com/tenants/bbbbbbbb/services/demo');
const shared = instance('/system', 'spiffe://example.com/system/services/demo');
const failures = [];
async function check(a, rpc, ns, tid, {kind = 'service', stale = false} = {}) {
  const method = '/' + service + rpc;
  function md(st) {
    const claims = {aud: 'demo', ns, tid, sub: st === 'user' ? 'u1' : 'caller-svc', st,
                    entitlements: {grants: ['DEMO_DEMO_SERVICE_VISIT', 'DEMO_DEMO_SERVICE_GRANT_ONLY']}};
    return {authorization: 'Bearer ' + JSON.stringify(claims)};
  }
  for (const [door, call] of [['authorize', () => a.authorize(md(kind), method)],
                             ['authenticate', () => a.authenticate(md('user'), undefined, method)]]) {
    const label = [door, rpc, ns, 'tid=' + tid].join(' ');
    try {
      await call();
      if (stale) failures.push(label + ': admitted stale token');
    } catch (e) {
      if (!stale || e.code !== 7 || !e.message.includes('stale tenant incarnation:')) {
        failures.push(label + ': ' + e.code + ' ' + e.message);
      }
    }
  }
}

for (const rpc of ['GetThing', 'SetThing']) {
  await check(beta, rpc, tenant, 'aaaaaaaa', {stale: true});
  await check(beta, rpc, tenant, 'bbbbbbbb');
  await check(beta, rpc, tenant, undefined);
  await check(shared, rpc, tenant, 'aaaaaaaa');
  await check(beta, rpc, '/system', undefined);
}
await check(beta, 'Visit', '/tenants/acme/users/u1', 'cccccccc', {kind: 'user'});
await check(beta, 'Visit', tenant, 'aaaaaaaa', {kind: 'user', stale: true});
await check(beta, 'Visit', tenant + '/users/u1', 'aaaaaaaa', {kind: 'user', stale: true});
await check(beta, 'Visit', tenant + '/users/u1', 'bbbbbbbb', {kind: 'user'});
await check(beta, 'GrantOnly', tenant, 'aaaaaaaa', {stale: true});
await check(beta, 'GrantOnly', tenant, 'bbbbbbbb');
assert.equal(failures.length, 0, failures.join('\n'));
`)
	if out, err := exec.Command(node, "--experimental-strip-types", "--no-warnings", filepath.Join(root, "check.mjs")).CombinedOutput(); err != nil {
		t.Fatalf("tenant incarnation: %v\n%s", err, out)
	}
}
