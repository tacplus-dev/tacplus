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
)

// tsHTTPClientHeadersDriver drives the rendered TypedClient against a local
// server that records every request.
const tsHTTPClientHeadersDriver = `
import assert from 'node:assert/strict';
import http from 'node:http';
import { TypedClient, HttpStatusError } from './chassis/httpclient/TypedClient.ts';
import { ValidationError, StatusCode } from './types/sys/errors/errors.js';

// A local server answering request n (from 1) with status(n) and body.
async function serve(status, body = '') {
  const seen = [];
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on('data', c => chunks.push(c));
    req.on('end', () => {
      seen.push({
        method: req.method,
        authorization: req.headers['authorization'],
        accept: req.headers['accept'],
        contentType: req.headers['content-type'],
        host: req.headers['host'],
        body: Buffer.concat(chunks).toString(),
      });
      res.writeHead(status(seen.length), { 'Content-Length': Buffer.byteLength(body) });
      res.end(body);
    });
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  const host = '127.0.0.1:' + server.address().port;
  return { seen, host, url: 'http://' + host + '/', close: () => new Promise(r => server.close(r)) };
}

const retryConfig = { maxRetries: 3, initialBackoffMs: 1, maxBackoffMs: 5, backoffMultiplier: 2, retryableStatusCodes: [401, 503] };
const client = provider => new TypedClient({ retryConfig, timeoutSeconds: 5 }, provider);
const raw = b => b;
async function failure(call) {
  try {
    await call();
  } catch (e) {
    assert.ok(e instanceof ValidationError, 'want a ValidationError, got ' + e);
    return e;
  }
  assert.fail('call did not fail');
}
function rotating(calls) {
  // Asynchronous, as reading a rotated token file is.
  return async () => {
    calls.n++;
    return { Authorization: 'Bearer token-' + calls.n, Accept: 'application/json' };
  };
}
console.info = () => {};

// The provider is called before every attempt: each retry carries the value it returns then.
{
  const s = await serve(n => (n < 3 ? 503 : 200), 'ok');
  const calls = { n: 0 };
  const got = await client(rotating(calls)).doGet(s.url, raw);
  assert.equal(got.toString(), 'ok');
  assert.deepEqual(s.seen.map(r => r.authorization), ['Bearer token-1', 'Bearer token-2', 'Bearer token-3']);
  assert.ok(s.seen.every(r => r.accept === 'application/json'));
  assert.equal(calls.n, 3);
  await s.close();
}

// A per-call provider replaces the client's for that call only.
{
  const s = await serve(() => 200, '{}');
  const c = client(() => ({ Authorization: 'Bearer client' }));
  await c.doGet(s.url, raw, { headers: () => ({ Authorization: 'Bearer call' }) });
  await c.doPostWithResponse(s.url, Buffer.from('{}'), raw);
  assert.deepEqual(s.seen.map(r => r.authorization), ['Bearer call', 'Bearer client']);
  await s.close();
}

// A 401 is not retried, even though retryConfig lists it: one attempt, one provider call.
{
  const s = await serve(() => 401);
  const calls = { n: 0 };
  const e = await failure(() => client(rotating(calls)).doGet(s.url, raw));
  assert.equal(e.code, StatusCode.UNAUTHENTICATED);
  assert.equal(s.seen.length, 1);
  assert.equal(calls.n, 1);
  await s.close();
}

// A provider failure fails the call before a request is sent.
{
  const s = await serve(() => 200);
  await failure(() => client(() => { throw new Error('token file unreadable'); }).doGet(s.url, raw));
  assert.equal(s.seen.length, 0);
  await s.close();
}

// A value node refuses (a token read with its newline) fails the call without the value in the error.
{
  const s = await serve(() => 200);
  const calls = { n: 0 };
  const e = await failure(() => client(() => { calls.n++; return { Authorization: 'Bearer secret-token-value\n' }; }).doGet(s.url, raw));
  assert.ok(!String(e.message).includes('secret-token-value') && !String(e.stack).includes('secret-token-value'), String(e.stack));
  assert.equal(s.seen.length, 0);
  assert.equal(calls.n, 1, 'an invalid header is not retried');
  await s.close();
}

// An invalid header name, here a whole "Authorization: Bearer ..." line, is not echoed either.
{
  const s = await serve(() => 200);
  const e = await failure(() => client(() => ({ 'Authorization: Bearer secret-token-value': 'x' })).doGet(s.url, raw));
  assert.ok(!String(e.message).includes('secret-token-value') && !String(e.stack).includes('secret-token-value'), String(e.stack));
  assert.equal(s.seen.length, 0);
  await s.close();
}

// The provider cannot set Content-Type, Content-Length or Host; a mutation's or POST's content type is the caller's.
{
  const s = await serve(() => 200);
  const c = client(() => ({ 'content-type': 'text/plain', 'Content-Length': '1', Host: 'evil.example', Authorization: 'Bearer t' }));
  const body = '{"metadata":{"labels":{"a":"b"}}}';
  await c.doMutation('PATCH', s.url, Buffer.from(body), { contentType: 'application/merge-patch+json' });
  await c.doMutation('PUT', s.url, Buffer.from(body));
  await c.doPostWithResponse(s.url, Buffer.from(body), (b) => b, { contentType: 'application/apply-patch+yaml' });
  assert.deepEqual(s.seen, [
    { method: 'PATCH', authorization: 'Bearer t', accept: undefined, contentType: 'application/merge-patch+json', host: s.host, body },
    { method: 'PUT', authorization: 'Bearer t', accept: undefined, contentType: 'application/json', host: s.host, body },
    { method: 'POST', authorization: 'Bearer t', accept: undefined, contentType: 'application/apply-patch+yaml', host: s.host, body },
  ]);
  // Without a body the client sets no Content-Type, and the provider's is still dropped.
  await c.doMutation('DELETE', s.url, null);
  assert.equal(s.seen[3].method, 'DELETE');
  assert.equal(s.seen[3].contentType, undefined);
  await s.close();
}

// 404 and 409 surface the status and the body; 409 is a conflict (ALREADY_EXISTS).
for (const [status, body, code] of [
  [404, '{"kind":"Status","reason":"NotFound","details":{"name":"t1"}}', StatusCode.NOT_FOUND],
  [409, '{"kind":"Status","reason":"AlreadyExists"}', StatusCode.ALREADY_EXISTS],
  [400, 'bad', StatusCode.INVALID_ARGUMENT],
  [403, 'no', StatusCode.UNAUTHENTICATED],
  [500, 'boom', StatusCode.INTERNAL],
]) {
  const s = await serve(() => status, body);
  const c = client();
  for (const e of [
    await failure(() => c.doGet(s.url, raw)),
    await failure(() => c.doPostWithResponse(s.url, Buffer.from('{}'), raw)),
    await failure(() => c.doMutation('PATCH', s.url, Buffer.from('{}'))),
  ]) {
    assert.ok(e instanceof HttpStatusError, status + ': ' + e);
    assert.equal(e.status, status);
    assert.equal(e.body.toString(), body);
    assert.equal(e.code, code, status + ': code ' + e.code);
    assert.equal(e.name, 'ValidationError');
  }
  assert.equal(s.seen.length, 3, status + ': a status the retry config does not list is one attempt per call');
  await s.close();
}
{
  const e = await failure(() => client().doGet('http://127.0.0.1:1/', raw));
  assert.ok(!(e instanceof HttpStatusError), 'a network error must not be an HttpStatusError');
}

// Header values never reach the logs. The TS client logs nothing per request,
// only one console.info at construction, so that is all there is to capture.
{
  const lines = [];
  for (const level of ['log', 'info', 'debug', 'warn', 'error', 'trace']) {
    console[level] = (...args) => lines.push(args.map(String).join(' '));
  }
  const SECRET = 'secret-header-value';
  const statuses = [503, 200, 409, 404];
  const s = await serve(n => statuses[(n - 1) % statuses.length], '{"echo":"response"}');
  const c = client(() => ({ Authorization: 'Bearer ' + SECRET, 'X-Api-Key': SECRET }));
  for (let i = 0; i < 4; i++) {
    await c.doGet(s.url, raw).catch(() => {});
    await c.doPostWithResponse(s.url, Buffer.from('{"post":"body"}'), raw).catch(() => {});
    await c.doMutation('PATCH', s.url, Buffer.from('{"patch":"body"}'), { contentType: 'application/merge-patch+json' }).catch(() => {});
  }
  await s.close();
  assert.ok(lines.length > 0, 'nothing logged; the check would prove nothing');
  for (const line of lines) {
    assert.ok(!line.includes(SECRET), 'a header value reached the logs: ' + line);
  }
}
process.stdout.write('ok\n');
`

// tsErrorsStub stands in for the generated types/sys/errors/errors.ts, whose
// enum node's type stripping cannot run: the same ValidationError (its
// prototype reset included) and the factories TypedClient imports.
const tsErrorsStub = `
export const StatusCode = { OK: 0, CANCELLED: 1, UNKNOWN: 2, INVALID_ARGUMENT: 3, DEADLINE_EXCEEDED: 4, NOT_FOUND: 5,
  ALREADY_EXISTS: 6, PERMISSION_DENIED: 7, RESOURCE_EXHAUSTED: 8, FAILED_PRECONDITION: 9, ABORTED: 10, OUT_OF_RANGE: 11,
  UNIMPLEMENTED: 12, INTERNAL: 13, UNAVAILABLE: 14, DATA_LOSS: 15, UNAUTHENTICATED: 16 };
export class ValidationError extends Error {
  constructor(code, message, cause) {
    super(cause ? message + ': ' + cause.message : message);
    this.name = 'ValidationError';
    this.code = code;
    Object.setPrototypeOf(this, ValidationError.prototype);
  }
}
export function newErrMissingInvalidData(cause, message) { return new ValidationError(StatusCode.INVALID_ARGUMENT, message, cause); }
export function newErrNotFound(message) { return new ValidationError(StatusCode.NOT_FOUND, message); }
export function newErrUnauthorized(cause, message) { return new ValidationError(StatusCode.UNAUTHENTICATED, message, cause); }
export function newErrGeneral(cause, message) { return new ValidationError(StatusCode.INTERNAL, message, cause); }
`

// TestTypeScriptHTTPClientHeadersAndErrors renders the real TypeScript typed
// HTTP client and drives it under node against a local server (#1292): a
// header provider is called on every attempt (a rotated value reaches the
// retry), a per-call one replaces the client's, it cannot set Content-Type,
// Content-Length or Host, its values never reach the logs, 404 and 409
// surface the status and body (409 a conflict), and a mutation's content type
// passes through.
func TestTypeScriptHTTPClientHeadersAndErrors(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH; skipping typed HTTP client behaviour check")
	}
	files := map[string]string{
		"package.json":                      `{"type": "module"}`,
		"chassis/httpclient/TypedClient.ts": readTSTemplate(t, "typescript/chassis/httpclient/TypedClient.ts.tmpl"),
		"types/sys/errors/errors.js":        tsErrorsStub,
		"driver.mjs":                        tsHTTPClientHeadersDriver,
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
	cmd := exec.CommandContext(ctx, node, filepath.Join(dir, "driver.mjs"))
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("driver did not finish within 60s:\n%s", out)
	}
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("driver failed: %v\n%s", err, out)
	}
}
