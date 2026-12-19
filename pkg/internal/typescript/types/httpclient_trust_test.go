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

// tsHTTPClientTrustDriver drives the rendered TypedClient against local HTTPS
// servers. node runs with NODE_EXTRA_CA_CERTS holding CA B, which signs
// server B, so Node's default CAs trust server B. SSL_CERT_FILE stands in for
// the OS trust store: CA B (DRIVER_MODE=system-b), or CA C, which trusts
// neither server (DRIVER_MODE=system-c).
const tsHTTPClientTrustDriver = `
import assert from 'node:assert/strict';
import fs from 'node:fs';
import https from 'node:https';
import tls from 'node:tls';
import { TypedClient, HttpStatusError, loadPubDefaultCerts } from './chassis/httpclient/TypedClient.ts';
import { ValidationError, StatusCode } from './types/sys/errors/errors.js';

// The client's construction banner is not the driver's output.
console.info = () => {};
const pem = name => fs.readFileSync('tls/' + name, 'utf8');

// A local HTTPS server with the named certificate (its chain, when the file
// holds several), answering "ok", or the given status and headers. It counts
// the TLS connections it is offered, completed or refused.
async function serve(name, status = 200, headers = {}) {
  const handler = (req, res) => { req.resume(); req.on('end', () => { res.writeHead(status, headers); res.end('ok'); }); };
  const server = https.createServer({ cert: pem(name + '.pem'), key: pem(name + '.key') }, handler);
  const s = { connections: 0 };
  server.on('connection', () => { s.connections++; });
  server.on('tlsClientError', () => {});
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  s.url = 'https://127.0.0.1:' + server.address().port + '/';
  s.close = () => new Promise(r => { server.closeAllConnections?.(); server.close(r); });
  return s;
}

const client = (...roots) => new TypedClient({
  retryConfig: { maxRetries: 0, initialBackoffMs: 1, maxBackoffMs: 1, backoffMultiplier: 1 },
  timeoutSeconds: 5,
  rootCerts: roots.map(r => ({ base64: Buffer.from(r).toString('base64') })),
});
const pubClient = (...roots) => new TypedClient(loadPubDefaultCerts({
  retryConfig: { maxRetries: 0, initialBackoffMs: 1, maxBackoffMs: 1, backoffMultiplier: 1 },
  timeoutSeconds: 5,
  rootCerts: roots.map(r => ({ base64: Buffer.from(r).toString('base64') })),
}));
const raw = b => b.toString();
const observed = [];
// A refused handshake names the reason: OpenSSL's untrusted-issuer errors.
const unknownIssuer = (e, name) => assert.match(e.message,
  /unable to verify the first certificate|unable to get local issuer certificate|self-signed certificate in certificate chain/,
  name + ': ' + e);
async function failure(call) {
  try {
    await call();
  } catch (e) {
    assert.ok(e instanceof ValidationError, 'want a ValidationError, got ' + e);
    return e;
  }
  assert.fail('call did not fail');
}

const b = await serve('server_b');
if (process.env.DRIVER_MODE === 'system-empty') {
  // An OS trust store with no root, and no rootCerts: nothing to trust.
  let thrown;
  try {
    pubClient();
  } catch (err) {
    thrown = err;
  }
  assert.ok(thrown instanceof ValidationError && thrown.code === StatusCode.INVALID_ARGUMENT
    && /OS trust store/.test(thrown.message), 'pub, empty OS store: ' + thrown);
  await b.close();
  process.stdout.write('ok\n');
  process.exit(0);
}
if (process.env.DRIVER_MODE === 'system-c') {
  // The OS trust store holds CA C only: load_pub_default_certs() trusts it,
  // not Node's default CAs, which hold CA B (NODE_EXTRA_CA_CERTS).
  unknownIssuer(await failure(() => pubClient().doGet(b.url, raw)), 'pub, OS store without CA B');
  unknownIssuer(await failure(() => pubClient(pem('ca_a.pem')).doGet(b.url, raw)), 'pub and CA A, OS store without CA B');
  await b.close();
  process.stdout.write('ok\n');
  process.exit(0);
}
// The control: Node's default CAs trust server B, so the checks below test the TypedClient.
const status = await new Promise((resolve, reject) =>
  https.get(b.url, res => { res.resume(); resolve(res.statusCode); }).on('error', reject));
assert.equal(status, 200, 'the default CAs do not trust CA B');

// A CA in the default CAs but not in rootCerts is refused.
let e = await failure(() => client(pem('ca_a.pem')).doGet(b.url, raw));
assert.ok(!(e instanceof HttpStatusError) && e.code !== StatusCode.INVALID_ARGUMENT, 'server B: ' + e);
unknownIssuer(e, 'server B');
e = await failure(() => client(pem('ca_a.pem')).doPostWithResponse(b.url, Buffer.from('{}'), raw));
assert.ok(!(e instanceof HttpStatusError) && e.code !== StatusCode.INVALID_ARGUMENT, 'server B, POST: ' + e);
unknownIssuer(e, 'server B, POST');
e = await failure(() => client(pem('ca_a.pem')).doMutation('DELETE', b.url, null));
assert.ok(!(e instanceof HttpStatusError) && e.code !== StatusCode.INVALID_ARGUMENT, 'server B, DELETE: ' + e);
unknownIssuer(e, 'server B, DELETE');
const keyed = new TypedClient({ timeoutSeconds: 5, retryConfig: { maxRetries: 0, initialBackoffMs: 1, maxBackoffMs: 1, backoffMultiplier: 1 },
  rootCerts: [{ base64: Buffer.from(pem('ca_a.pem')).toString('base64') }] }, () => ({ 'X-Test': '1' }));
e = await failure(() => keyed.doGet(b.url, raw));
assert.ok(!(e instanceof HttpStatusError) && e.code !== StatusCode.INVALID_ARGUMENT, 'server B, with a header provider: ' + e);
unknownIssuer(e, 'server B, with a header provider');

// load_pub_default_certs() trusts the OS trust store (SSL_CERT_FILE: CA B),
// alone or with rootCerts.
assert.equal(await pubClient().doGet(b.url, raw), 'ok', 'pub, OS store with CA B');
assert.equal(await pubClient(pem('ca_a.pem')).doGet(b.url, raw), 'ok', 'pub and CA A, OS store with CA B');
assert.equal(await new TypedClient({ timeoutSeconds: 5, pubDefaultCerts: true }).doGet(b.url, raw), 'ok', 'pubDefaultCerts from JSON');

// A Node that cannot list the system CA certificates fails building a pub
// client, never falling back to its bundled CAs.
const getCACertificates = tls.getCACertificates;
tls.getCACertificates = undefined;
let thrownOld;
try {
  pubClient();
} catch (err) {
  thrownOld = err;
}
tls.getCACertificates = getCACertificates;
assert.ok(thrownOld instanceof ValidationError && thrownOld.code === StatusCode.INTERNAL
  && /Node >= 22.15/.test(thrownOld.message), 'pub on an old Node: ' + thrownOld);

await b.close();

// A client that trusts no root, or an entry with no certificate, is a
// configuration error: it fails construction.
for (const [name, make] of [
  ['no config', () => new TypedClient()],
  ['no rootCerts', () => new TypedClient({ timeoutSeconds: 5 })],
  ['entry without a certificate', () => client('not a certificate\n')],
  ['entry with a corrupt certificate', () => client(pem('ca_a.pem')
    + '-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n')],
  ['entry with a truncated block', () => client(pem('ca_a.pem') + '-----BEGIN CERTIFICATE-----\nMIIB\n')],
]) {
  let thrown;
  try {
    make();
  } catch (err) {
    thrown = err;
  }
  assert.ok(thrown instanceof ValidationError && thrown.code === StatusCode.INVALID_ARGUMENT, name + ': ' + thrown);
}
assert.ok(String((() => { try { new TypedClient({}); } catch (err) { return err.message; } })()).includes('root_certs'),
  'the error does not name root_certs');

// The configured CA is accepted, every certificate of an entry included.
const a = await serve('server_a');
for (const [name, roots] of [
  ['CA A', [pem('ca_a.pem')]],
  ['CA A, second entry', [pem('ca_c.pem'), pem('ca_a.pem')]],
  ['CA A, second in one entry', [pem('ca_c.pem') + pem('ca_a.pem')]],
]) {
  assert.equal(await client(...roots).doGet(a.url, raw), 'ok', name);
}
assert.equal(await pubClient(pem('ca_a.pem')).doGet(a.url, raw), 'ok', 'pub and CA A, server A');
await a.close();

// A redirect to an untrusted server: the client never follows a redirect
// (with or without a header provider), so trusted server A's 307 to server B
// ends the call with its status, and server B is never contacted; no
// connection could fall back to another agent's CAs.
const b2 = await serve('server_b');
const redirect = await serve('server_a', 307, { Location: b2.url });
for (const [name, c] of [['no provider', client(pem('ca_a.pem'))], ['header provider', new TypedClient({ timeoutSeconds: 5,
  retryConfig: { maxRetries: 0, initialBackoffMs: 1, maxBackoffMs: 1, backoffMultiplier: 1 },
  rootCerts: [{ base64: Buffer.from(pem('ca_a.pem')).toString('base64') }] }, () => ({ 'X-Test': '1' }))]]) {
  let thrown;
  try {
    await c.doGet(redirect.url, raw);
  } catch (err) {
    thrown = err;
  }
  assert.ok(thrown instanceof HttpStatusError && thrown.status === 307, 'a redirect to server B, ' + name + ': ' + thrown);
}
assert.equal(b2.connections, 0, 'the client contacted server B after a redirect');
await redirect.close();
await b2.close();

// An intermediate CA, or the server's own leaf, as the only root (deviation
// 11): Node needs a chain to a self-signed root (no allowPartialTrustChain),
// so both are refused; the chain's self-signed root is accepted.
const si = await serve('server_i');
assert.equal(await client(pem('chain_root.pem')).doGet(si.url, raw), 'ok', 'the chain\'s root');
for (const [name, anchor] of [['intermediate', 'chain_int.pem'], ['leaf', 'server_i_leaf.pem']]) {
  const err = await failure(() => client(pem(anchor)).doGet(si.url, raw));
  assert.ok(!(err instanceof HttpStatusError) && err.code !== StatusCode.INVALID_ARGUMENT, name + ': ' + err);
  const m = /unable to get issuer certificate|unable to get local issuer certificate|unable to verify the first certificate/.exec(err.message);
  assert.ok(m, name + ' as the only root: ' + err);
  observed.push('typescript ' + name + ' as the only root: refused, ' + m[0]);
}
await si.close();
fs.writeFileSync('observed.txt', observed.join('\n') + '\n');
process.stdout.write('ok\n');
process.exit(0);
`

// TestTypeScriptHTTPClientTrustsOnlyRootCerts renders the real TypeScript
// typed HTTP client and drives it under node against local HTTPS servers
// (tacplus#1300): it trusts exactly rootCerts, never Node's default CAs; it
// loads every certificate of an entry; with no rootCerts, or an entry with no
// certificate, it fails construction; load_pub_default_certs() adds the OS
// trust store (SSL_CERT_FILE), never Node's default CAs; a redirect to an
// untrusted server is never followed; and an intermediate or leaf as the only
// root is refused.
func TestTypeScriptHTTPClientTrustsOnlyRootCerts(t *testing.T) {
	node, err := exec.LookPath("node")
	trusttestpki.RequireTool(t, err == nil, "node")
	files := map[string]string{
		"package.json":                      `{"type": "module"}`,
		"chassis/httpclient/TypedClient.ts": readTSTemplate(t, "typescript/chassis/httpclient/TypedClient.ts.tmpl"),
		"types/sys/errors/errors.js":        tsErrorsStub,
		"driver.mjs":                        tsHTTPClientTrustDriver,
	}
	for name, content := range trusttestpki.Generate(t) {
		files["tls/"+name] = content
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

	// An empty directory: the OS trust store is SSL_CERT_FILE alone.
	if err := os.Mkdir(filepath.Join(dir, "no-cert-dir"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tls", "empty.pem"), nil, 0o644); err != nil {
		t.Fatalf("write empty.pem: %v", err)
	}
	for _, mode := range []struct{ name, osStore string }{{"system-b", "ca_b.pem"}, {"system-c", "ca_c.pem"}, {"system-empty", "empty.pem"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		cmd := exec.CommandContext(ctx, node, filepath.Join(dir, "driver.mjs"))
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "NODE_EXTRA_CA_CERTS="+filepath.Join(dir, "tls", "ca_b.pem"),
			"SSL_CERT_FILE="+filepath.Join(dir, "tls", mode.osStore), "SSL_CERT_DIR="+filepath.Join(dir, "no-cert-dir"),
			"DRIVER_MODE="+mode.name)
		out, err := cmd.CombinedOutput()
		timedOut := ctx.Err() != nil
		cancel()
		if timedOut {
			t.Fatalf("%s: driver did not finish within 60s:\n%s", mode.name, out)
		}
		if err != nil || strings.TrimSpace(string(out)) != "ok" {
			t.Fatalf("%s: driver failed: %v\n%s", mode.name, err, out)
		}
	}
	if observed, err := os.ReadFile(filepath.Join(dir, "observed.txt")); err == nil {
		t.Logf("observed:\n%s", observed)
	}
}
