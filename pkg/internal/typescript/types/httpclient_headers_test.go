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

// tsHTTPClientHeadersDriver drives the rendered TypedClient against a local
// server that records every request.
const tsHTTPClientHeadersDriver = `
import assert from 'node:assert/strict';
import fs from 'node:fs';
import http from 'node:http';
import util from 'node:util';
import { TypedClient, HttpStatusError, ResponseHeaders } from './chassis/httpclient/TypedClient.ts';
import { ValidationError, StatusCode } from './types/sys/errors/errors.js';

// A local server answering request n (from 1) with status(n), headers(n) and body.
async function serve(status, body = '', headers = () => ({})) {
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
      const code = status(seen.length);
      res.writeHead(code, { 'X-Request-Id': 'req-' + code, ...headers(seen.length), 'Content-Length': Buffer.byteLength(body) });
      res.end(body);
    });
  });
  await new Promise(r => server.listen(0, '127.0.0.1', r));
  const host = '127.0.0.1:' + server.address().port;
  return { seen, host, url: 'http://' + host + '/', close: () => new Promise(r => server.close(r)) };
}

const retryConfig = { maxRetries: 3, initialBackoffMs: 1, maxBackoffMs: 5, backoffMultiplier: 2, retryableStatusCodes: [401, 503] };
// The client trusts only its configured roots (tacplus#1300), and a client with
// none fails construction: every client here has one.
const rootCerts = [{ base64: fs.readFileSync('tls/ca.pem').toString('base64') }];
const client = provider => new TypedClient({ retryConfig, timeoutSeconds: 5, rootCerts }, provider);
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

// A provider failure fails the call before a request is sent: an INTERNAL error, a
// ValidationError from the provider included, with the provider's error as the cause.
{
  const s = await serve(() => 200);
  const e = await failure(() => client(() => { throw new Error('token file unreadable'); }).doGet(s.url, raw));
  assert.equal(e.code, StatusCode.INTERNAL);
  const expired = new ValidationError(StatusCode.UNAUTHENTICATED, 'token expired');
  const typed = await failure(() => client(() => { throw expired; }).doGet(s.url, raw));
  assert.equal(typed.code, StatusCode.INTERNAL);
  assert.ok(typed !== expired && typed.cause === expired, 'want the provider\'s error as the cause, got ' + typed.cause);
  assert.ok(typed.message.startsWith('Header provider failed'), typed.message);
  assert.equal(s.seen.length, 0);
  await s.close();
}

// A provider whose own HTTP call fails with a status error (a token endpoint answering 404) fails
// the call with an INTERNAL ValidationError that is not an HttpStatusError: the token endpoint's
// 404, headers and body are not the resource's. The provider's error is the cause.
{
  const token = await serve(() => 404, 'no such token');
  const resource = await serve(() => 200);
  const tokenClient = client();
  const fromTokenEndpoint = async () => {
    await tokenClient.doGet(token.url, raw);
    return { Authorization: 'Bearer t' };
  };
  const c = client(fromTokenEndpoint);
  const plain = client();
  for (const call of [
    () => c.doGet(resource.url, raw),
    () => c.doPostResponse(resource.url, Buffer.from('{}'), raw),
    () => c.doMutation('PATCH', resource.url, Buffer.from('{}')),
    () => plain.doGetResponse(resource.url, raw, { headers: fromTokenEndpoint }),
  ]) {
    const e = await failure(call);
    assert.ok(!(e instanceof HttpStatusError), 'the provider\'s status reads as the call\'s: ' + e);
    assert.equal(e.code, StatusCode.INTERNAL);
    assert.ok(e.cause instanceof HttpStatusError && e.cause.status === 404, 'want the provider\'s 404 as the cause, got ' + e.cause);
    for (const shown of [util.inspect(e), JSON.stringify(e)]) {
      assert.ok(!shown.includes('no such token'), 'printing the error showed the provider\'s body: ' + shown);
    }
  }
  assert.equal(token.seen.length, 4);
  assert.equal(resource.seen.length, 0);
  await token.close();
  await resource.close();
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
    await failure(() => c.doGetResponse(s.url, raw)),
    await failure(() => c.doPostResponse(s.url, Buffer.from('{}'), raw)),
  ]) {
    assert.ok(e instanceof HttpStatusError, status + ': ' + e);
    assert.equal(e.status, status);
    assert.equal(e.headers.get('x-request-id'), 'req-' + status, status + ': headers ' + e.headers.names());
    assert.equal(e.body.toString(), body);
    assert.equal(e.code, code, status + ': code ' + e.code);
    assert.equal(e.name, 'ValidationError');
  }
  assert.equal(s.seen.length, 5, status + ': a status the retry config does not list is one attempt per call');
  await s.close();
}
{
  const e = await failure(() => client().doGet('http://127.0.0.1:1/', raw));
  assert.ok(!(e instanceof HttpStatusError), 'a network error must not be an HttpStatusError');
}

// The response variants return the decoded body with the status code and the headers of the
// response that ended the call: a registry's Link header, a JWKS endpoint's Cache-Control.
{
  const s = await serve(n => (n === 1 ? 503 : 200), '{"tags":["a","b"]}', n => (n === 1
    ? { 'X-Attempt': String(n) }
    : { 'X-Attempt': String(n), Link: '</v2/tags/list?last=b&n=2>; rel="next"', 'Cache-Control': ['public', 'max-age=300'] }));
  const r = await client().doGetResponse(s.url, raw);
  assert.equal(r.status, 200);
  assert.equal(r.body.toString(), '{"tags":["a","b"]}');
  assert.ok(r.headers instanceof ResponseHeaders);
  assert.equal(r.headers.get('Link'), '</v2/tags/list?last=b&n=2>; rel="next"');
  assert.deepEqual(r.headers.getAll('cache-control'), ['public', 'max-age=300']);
  // The headers are the final attempt's, not the 503's.
  assert.equal(r.headers.get('x-attempt'), '2');
  await s.close();
}

// A token endpoint (OAuth/STS) takes an application/x-www-form-urlencoded body and answers with
// JSON the caller reads: doPostResponse sends the caller's content type and returns the body
// with the response's headers.
{
  const s = await serve(() => 200, '{"access_token":"at","expires_in":3600}', () => ({ 'Cache-Control': 'no-store' }));
  const form = 'grant_type=client_credentials&scope=read+write';
  const r = await client().doPostResponse(s.url, Buffer.from(form), raw, { contentType: 'application/x-www-form-urlencoded' });
  assert.equal(s.seen[0].contentType, 'application/x-www-form-urlencoded');
  assert.equal(s.seen[0].body, form);
  assert.equal(r.status, 200);
  assert.equal(r.body.toString(), '{"access_token":"at","expires_in":3600}');
  assert.equal(r.headers.get('Cache-Control'), 'no-store');
  await s.close();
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
  // The responses carry a secret too: a response header value is not logged either.
  const s = await serve(n => statuses[(n - 1) % statuses.length], '{"echo":"response"}', () => ({ 'Set-Cookie': 'session=' + SECRET }));
  const c = client(() => ({ Authorization: 'Bearer ' + SECRET, 'X-Api-Key': SECRET }));
  let checked = 0;
  let responses = 0;
  for (let i = 0; i < 4; i++) {
    await c.doGet(s.url, raw).catch(() => {});
    await c.doPostWithResponse(s.url, Buffer.from('{"post":"body"}'), raw).catch(() => {});
    await c.doMutation('PATCH', s.url, Buffer.from('{"patch":"body"}'), { contentType: 'application/merge-patch+json' }).catch(() => {});
    // A status error, logged the common ways, shows neither its headers nor its body.
    for (const e of [
      await c.doGetResponse(s.url, raw).catch(err => err),
      await c.doPostResponse(s.url, Buffer.from('{"post":"body"}'), raw).catch(err => err),
    ]) {
      if (!(e instanceof HttpStatusError)) {
        // A response, printed the common ways, shows no header value either.
        assert.equal(e.headers.get('set-cookie'), 'session=' + SECRET);
        for (const shown of [util.inspect(e), JSON.stringify(e), Object.keys(e).join(','), JSON.stringify({ ...e }),
          util.inspect({ ...e }), String(e.headers), util.inspect(e.headers), JSON.stringify(e.headers)]) {
          assert.ok(!shown.includes(SECRET), 'a response showed a header value: ' + shown);
        }
        responses++;
        continue;
      }
      checked++;
      assert.equal(e.headers.get('set-cookie'), 'session=' + SECRET);
      for (const shown of [util.inspect(e), JSON.stringify(e), Object.keys(e).join(',')]) {
        assert.ok(!shown.includes(SECRET) && !shown.includes('echo'), 'a status error showed its headers or body: ' + shown);
      }
    }
  }
  await s.close();
  assert.ok(checked > 0 && responses > 0, 'no status error or no response was printed; the check would prove nothing');
  assert.ok(lines.length > 0, 'nothing logged; the check would prove nothing');
  for (const line of lines) {
    assert.ok(!line.includes(SECRET), 'a header value reached the logs: ' + line);
  }
}
// The client never follows a redirect, with a header provider or without one, so a provider's
// headers (an API key here, not only Authorization) never reach another origin. With a provider
// or without, the redirect ends the call with an HttpStatusError.
{
  const target = await serve(() => 200, 'target');
  // 127.0.0.1 and localhost are different hosts; two local servers differ only in port.
  const redirectors = [];
  for (const location of [target.url.replace('127.0.0.1', 'localhost'), target.url]) {
    redirectors.push(await serve(() => 307, '', () => ({ Location: location })));
  }
  for (const r of redirectors) {
    const keyed = client(() => ({ 'X-Api-Key': 'secret-api-key' }));
    const c = client();
    for (const call of [
      () => keyed.doGetResponse(r.url, raw),
      () => keyed.doPostResponse(r.url, Buffer.from('{}'), raw),
      () => keyed.doMutation('PATCH', r.url, Buffer.from('{}')),
      () => c.doGetResponse(r.url, raw),
      () => c.doPostResponse(r.url, Buffer.from('{}'), raw),
      () => c.doMutation('PATCH', r.url, Buffer.from('{}')),
    ]) {
      const e = await failure(call);
      assert.ok(e instanceof HttpStatusError && e.status === 307, 'want an HttpStatusError with the 307, got ' + e);
    }
    await r.close();
  }
  assert.deepEqual(target.seen, [], 'a redirect was followed');
  await target.close();
}
// An unfollowed redirect on a call with a header provider is an HttpStatusError (INTERNAL)
// carrying the status, the headers (location among them) and the body, never a deserialization
// error or, for a mutation, a success; it is not retried, even when the retry config lists its
// status, and printing it shows no header value.
{
  const LOCATION = 'https://elsewhere.example/moved-here';
  const s = await serve(() => 308, 'moved', () => ({ Location: LOCATION }));
  const strict = b => { throw new Error('not a body: ' + b); };
  const retry308 = { ...retryConfig, retryableStatusCodes: [308, 503] };
  const keyed = new TypedClient({ retryConfig: retry308, timeoutSeconds: 5, rootCerts }, () => ({ 'X-Api-Key': 'k' }));
  const plain = new TypedClient({ retryConfig: retry308, timeoutSeconds: 5, rootCerts });
  const key = { headers: () => ({ 'X-Api-Key': 'k' }) };
  for (const call of [
    () => keyed.doGet(s.url, strict),
    () => keyed.doGetResponse(s.url, strict),
    () => keyed.doPostWithResponse(s.url, Buffer.from('{}'), strict),
    () => keyed.doPostResponse(s.url, Buffer.from('{}'), strict),
    () => keyed.doMutation('PATCH', s.url, Buffer.from('{}')),
    () => keyed.doMutation('DELETE', s.url, null),
    () => plain.doGetResponse(s.url, strict, key),
    () => plain.doPostResponse(s.url, Buffer.from('{}'), strict, key),
    () => plain.doMutation('PUT', s.url, Buffer.from('{}'), key),
  ]) {
    s.seen.length = 0;
    const e = await failure(call);
    assert.ok(e instanceof HttpStatusError, 'want an HttpStatusError, got ' + e);
    assert.equal(e.status, 308);
    assert.equal(e.headers.get('Location'), LOCATION);
    assert.equal(e.body.toString(), 'moved');
    assert.equal(e.code, StatusCode.INTERNAL);
    // Only the GET calls can tell a retried redirect apart: POST and mutations are single-attempt anyway.
    assert.equal(s.seen.length, 1, 'a redirect is not retried');
    for (const shown of [util.inspect(e), JSON.stringify(e), String(e), util.inspect(e.headers), JSON.stringify(e.headers)]) {
      assert.ok(!shown.includes(LOCATION), 'printing the error showed a header value: ' + shown);
    }
  }
  await s.close();
}

// A 3xx without a header provider is an HttpStatusError too (the client follows no redirect):
// a 300, a 304 and a 3xx without Location, for every call, never a deserialization error or, for
// a mutation, a success.
for (const [status, body, extra] of [[300, 'final 300', { Location: '/choice' }], [304, '', {}], [302, 'final 302', {}]]) {
  const s = await serve(() => status, body, () => extra);
  const c = client();
  const strict = b => { throw new Error('not a body: ' + b); };
  for (const call of [
    () => c.doGet(s.url, strict),
    () => c.doGetResponse(s.url, strict),
    () => c.doPostWithResponse(s.url, Buffer.from('{}'), strict),
    () => c.doMutation('PATCH', s.url, Buffer.from('{}')),
    () => c.doMutation('DELETE', s.url, null),
  ]) {
    s.seen.length = 0;
    const e = await failure(call);
    assert.ok(e instanceof HttpStatusError, status + ': want an HttpStatusError, got ' + e);
    assert.equal(e.status, status);
    assert.equal(e.body.toString(), body);
    assert.equal(e.headers.get('x-request-id'), 'req-' + status);
    assert.equal(e.code, StatusCode.INTERNAL);
    assert.equal(s.seen.length, 1);
  }
  await s.close();
}

// ResponseHeaders: lookups ignore case, a repeated header keeps each value, a spread copy of a
// response keeps its headers, and printing shows the names only.
{
  const s = await serve(() => 200, '{}', () => ({ 'Set-Cookie': ['a=secret-one', 'b=secret-two'], 'X-Thing': 'v' }));
  const r = await client().doGetResponse(s.url, raw);
  assert.deepEqual(r.headers.getAll('SET-COOKIE'), ['a=secret-one', 'b=secret-two']);
  assert.equal(r.headers.get('set-cookie'), 'a=secret-one');
  assert.ok(r.headers.has('x-thing') && !r.headers.has('x-missing'));
  assert.equal(r.headers.get('x-missing'), undefined);
  assert.deepEqual(r.headers.getAll('x-missing'), []);
  assert.ok(r.headers.names().includes('set-cookie') && r.headers.names().includes('x-thing'));
  const copy = { ...r };
  assert.equal(copy.headers.get('X-Thing'), 'v');
  for (const shown of [util.inspect(r), util.inspect(copy), JSON.stringify(r), JSON.stringify(copy), String(r.headers)]) {
    assert.ok(!shown.includes('secret-') && shown.includes('set-cookie'), 'printing showed a header value or no names: ' + shown);
  }
  // getAll returns a copy: changing it does not change the headers.
  r.headers.getAll('set-cookie').push('c=3');
  assert.equal(r.headers.getAll('set-cookie').length, 2);
  await s.close();
}

// The TS client logs no request or response body at any level (its only log line is the
// constructor's console.info), so there is no trace path to redact: this guards that a
// form-encoded token request's secret, and its answer's, stay out of the console, on success,
// on a retried GET, on error statuses and on a redirect. It is a guard, not a fix: it passes as
// long as the client logs no body.
{
  const lines = [];
  const saved = {};
  for (const level of ['log', 'info', 'debug', 'warn', 'error', 'trace']) {
    saved[level] = console[level];
    console[level] = (...args) => lines.push(args.map(String).join(' '));
  }
  const SECRET = 'secret-body-value';
  const form = Buffer.from('grant_type=client_credentials&client_secret=' + SECRET);
  const formOptions = { contentType: 'application/x-www-form-urlencoded' };
  const statuses = [200, 503, 503, 200, 400, 500, 503, 302];
  try {
    const s = await serve(n => statuses[(n - 1) % statuses.length], 'access_token=' + SECRET,
      () => ({ 'Content-Type': 'application/x-www-form-urlencoded' }));
    const c = client();
    // 200: a token answer.
    await c.doPostResponse(s.url, form, raw, formOptions);
    // 503, 503, 200: a GET retried twice before its answer.
    await c.doGetResponse(s.url, raw);
    // 400 and 500: error statuses on a POST and a mutation.
    await failure(() => c.doPostResponse(s.url, form, raw, formOptions));
    await failure(() => c.doMutation('PUT', s.url, form, formOptions));
    // 503 and the 302 it is retried into: a redirect ends a retried GET.
    await failure(() => c.doGet(s.url, raw));
    assert.equal(s.seen.length, statuses.length, 'not every status was exercised: ' + s.seen.length);
    await s.close();
  } finally {
    Object.assign(console, saved);
  }
  // The constructor's console.info is the one line the client logs: it shows the capture works.
  assert.ok(lines.length > 0, 'nothing logged; the check would prove nothing');
  for (const line of lines) {
    assert.ok(!line.includes(SECRET), 'a body reached the logs: ' + line);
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
		"tls/ca.pem":                        trusttestpki.Generate(t)["ca_a.pem"],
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
