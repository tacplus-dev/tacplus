# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0
#
# The Python W2S leg of cross-test/rotation-clients (tacplus#323): the
# generated Python W2S client (w2sm: SSE and WebSocket over httpx and
# websockets) through the fixture's stand-in of the gateway's W2S wire
# (tacplus-dev/gateway#67) to the generated Go server, run by the Go
# fixture's TestRotationClients. The callers below are plain caller code:
# nothing in them mentions rotation. Each stream must outlive several token
# lifetimes with no loss, duplication or reordering, on one handler call with
# one context.
#
# Env: ROTATION_W2S_URL (the stand-in gateway in front of the server with the
# sibling), ROTATION_W2S_PLAIN_URL (in front of the plain service only),
# ROTATION_CONTROL (tokens, the handler's ends and the stand-in's legs),
# ROTATION_TOKEN_LIFETIME_MS, PY_W2SM and PY_PB (the generated modules).

import asyncio
import importlib
import json
import os
import time
import traceback
import urllib.parse
import urllib.request

ServiceManager = importlib.import_module(os.environ["PY_W2SM"]).ServiceManager
pb = importlib.import_module(os.environ["PY_PB"])

URL = os.environ["ROTATION_W2S_URL"]
PLAIN_URL = os.environ["ROTATION_W2S_PLAIN_URL"]
CONTROL = os.environ["ROTATION_CONTROL"]
LIFETIME = int(os.environ["ROTATION_TOKEN_LIFETIME_MS"]) / 1000
# Several token lifetimes.
STREAM_FOR = 3 * LIFETIME

OK = 0
PERMISSION_DENIED = 7
UNAUTHENTICATED = 16


def check_sequence(what, got, n):
    first_gap = next((i + 1 for i, seq in enumerate(got) if seq != i + 1), None)
    assert len(got) == n, f"{what}: got {len(got)} messages, want {n} (loss or duplication; first wrong at {first_gap})"
    for i, seq in enumerate(got):
        assert seq == i + 1, f"{what}: message {i} is seq {seq}, want {i + 1} (reordering, loss or duplication)"


def _get(path):
    with urllib.request.urlopen(f"{CONTROL}{path}", timeout=10) as resp:
        return resp.read().decode("utf-8")


async def control(path):
    return await asyncio.to_thread(_get, path)


class TokenSource:
    """The caller's token provider: alice's tokens, until revoked (the mint
    fails) or impersonating (another subject's)."""

    def __init__(self):
        self.subject = "alice@example.com"
        self.revoked = False

    async def __call__(self):
        if self.revoked:
            raise RuntimeError("identity: caller revoked")
        return await control("/token?sub=" + urllib.parse.quote(self.subject))


class Client:
    def __init__(self, url, src):
        self.sm = ServiceManager.with_token_provider(url, src)
        self.api = self.sm.w2s_clients.rotationclients.viewer_service_client

    async def close(self):
        await self.sm.close()


async def handler_end(method, within=10.0):
    deadline = time.monotonic() + within
    while True:
        ends = json.loads(await control("/ends"))
        if ends:
            assert len(ends) == 1, f"{method}: {len(ends)} handler calls, want one: {ends}"
            assert ends[0]["method"] == method, f"handler end is {ends[0]['method']}, want {method}"
            return ends[0]
        assert time.monotonic() < deadline, f"{method}: the handler did not return within {within}s"
        await asyncio.sleep(0.05)


async def legs():
    """The legs the stand-in gateway opened since the last call."""
    return json.loads(await control("/legs"))


def tick(seq, m):
    return pb.Tick(seq=seq, m=m)


def code_of(err):
    """The gRPC code a generated client's error carries (its ProtoError's)."""
    error = getattr(err, "error", None)
    return getattr(error, "code", None)


async def bidi_both_ways():
    """The bidi stream (WebSocket) both ways at once across several lifetimes."""
    c = Client(URL, TokenSource())
    await legs()
    echoed = []
    connects = 0

    def on_connect(_handle):
        nonlocal connects
        connects += 1

    handle = c.api.assist_ticks(on_connect, lambda m: echoed.append(m.seq))
    start = time.monotonic()
    sent = 0
    while time.monotonic() - start < STREAM_FOR:
        sent += 1
        await handle.send(tick(sent, "up"))
        await asyncio.sleep(0.002)
    deadline = time.monotonic() + 5
    while len(echoed) < sent and time.monotonic() < deadline:
        await asyncio.sleep(0.01)
    await handle.close()
    check_sequence("bidi echoed", echoed, sent)
    assert connects == 1, f"bidi: the caller's stream connected {connects} times, want once"
    end = await handler_end("AssistTicks")
    assert end["sameContext"], "bidi: the handler saw more than one context"
    assert end["received"] == sent and end["inOrder"], f"bidi: the handler received {end}"
    assert end["subject"] == "alice@example.com", f"bidi: the handler's caller is {end['subject']}"
    opened = await legs()
    assert opened["rotated"] >= 2, f"bidi: {opened} legs, want several rotations: the stream did not rotate"
    await c.close()
    print(f"bidi: {sent} ticks both ways across {opened['rotated']} rotations, one handler call")


async def server_stream():
    """A server stream (SSE) across several lifetimes, ended OK by the handler."""
    c = Client(URL, TokenSource())
    await legs()
    want = int(STREAM_FOR / 0.05)
    got = [m.seq async for m in c.api.generate_ticks(tick(want, "down"))]
    check_sequence("server stream", got, want)
    end = await handler_end("GenerateTicks")
    assert end["code"] == "OK" and end["sameContext"], f"server stream: handler end {end}"
    opened = await legs()
    assert opened["rotated"] >= 2, f"server stream: {opened} legs, want several rotations: the stream did not rotate"
    await c.close()
    print(f"server stream: {want} ticks across {opened['rotated']} rotations, one handler call")


async def client_stream():
    """A client stream (WebSocket) across several lifetimes: one answer counting every tick."""
    c = Client(URL, TokenSource())
    await legs()
    sent = 0

    async def ticks():
        nonlocal sent
        start = time.monotonic()
        while time.monotonic() - start < STREAM_FOR:
            sent += 1
            yield tick(sent, "up")
            await asyncio.sleep(0.005)

    resp = await c.api.send_ticks(ticks())
    assert resp.seq == sent and resp.m == "in-order", f"client stream: the handler answered {resp.seq} {resp.m}, want {sent} in-order"
    end = await handler_end("SendTicks")
    assert end["sameContext"], "client stream: the handler saw more than one context"
    opened = await legs()
    assert opened["rotated"] >= 2, f"client stream: {opened} legs, want several rotations: the stream did not rotate"
    await c.close()
    print(f"client stream: {sent} ticks across {opened['rotated']} rotations, one handler call")


async def stream_error(stream):
    opened = time.monotonic()
    ticks = 0
    try:
        async for _ in stream:
            ticks += 1
    except Exception as err:  # noqa: BLE001 - the generated client's error, its code read below
        return code_of(err), time.monotonic() - opened, ticks, err
    return OK, time.monotonic() - opened, ticks, None


async def first_tick(stream):
    """Reads the stream's first tick: it is open (and its session named)."""
    await stream.__anext__()


async def another_subject_refused():
    """A rotation with another subject's token is refused: PERMISSION_DENIED."""
    src = TokenSource()
    c = Client(URL, src)
    stream = c.api.generate_ticks(tick(0, "down"))
    await first_tick(stream)
    src.subject = "mallory@example.com"
    code, took, ticks, err = await stream_error(stream)
    assert ticks > 0, "another subject: no tick arrived before the refusal"
    assert code == PERMISSION_DENIED, f"another subject: the stream ended with {code} ({err}), want PERMISSION_DENIED"
    assert took < 2 * LIFETIME + 3, f"another subject: the stream lasted {took:.1f}s"
    end = await handler_end("GenerateTicks")
    assert end["cancelled"] and end["subject"] == "alice@example.com", f"another subject: handler end {end}"
    await c.close()
    print(f"another subject: refused PERMISSION_DENIED after {took:.1f}s")


async def revoked_cut_off():
    """A revoked caller is cut off within one lifetime: UNAUTHENTICATED."""
    src = TokenSource()
    c = Client(URL, src)
    stream = c.api.generate_ticks(tick(0, "down"))
    await first_tick(stream)
    src.revoked = True
    code, took, _, err = await stream_error(stream)
    assert code == UNAUTHENTICATED, f"revoked: the stream ended with {code} ({err}), want UNAUTHENTICATED"
    assert took < LIFETIME + 3, f"revoked: the stream lasted {took:.1f}s, want it cut off within one lifetime"
    end = await handler_end("GenerateTicks")
    assert end["cancelled"], f"revoked: the handler's context was not cancelled: {end}"
    await c.close()
    print(f"revoked: cut off UNAUTHENTICATED after {took:.1f}s")


def step(name):
    """Mark a step of a leg (`--- <leg>/<step>`): run.sh names the last one reached."""
    print(f"--- {name}", flush=True)


async def falls_back_to_plain():
    """Through a gateway whose backend has no sibling: the plain method, ended at exp.

    The gateway's plain path ends an SSE stream with the error's message and no
    gRPC code, so the code is not asserted.
    """
    c = Client(PLAIN_URL, TokenSource())
    step("falls_back_to_plain/read")
    code, took, ticks, err = await stream_error(c.api.generate_ticks(tick(0, "down")))
    assert ticks > 0, f"fallback: no tick arrived on the plain method ({err})"
    assert err is not None, "fallback: the plain stream ended OK, want an error at its token's exp"
    assert took < LIFETIME + 3, f"fallback: the plain stream lasted {took:.1f}s"
    step("falls_back_to_plain/end")
    await handler_end("GenerateTicks")
    await c.close()
    print(f"fallback: the plain method, ended at exp after {took:.1f}s", flush=True)


# A leg lasts a few token lifetimes; one that outlives this hangs.
LEG_TIMEOUT = 60.0


def leg_error(err):
    """One short line for run.sh, which quotes it in the build's verdict."""
    if isinstance(err, asyncio.TimeoutError):
        return f"LegError: hung for {LEG_TIMEOUT:.0f}s"
    code = code_of(err)
    if code is not None:
        return f"LegError: code {code} {err}"
    return f"LegError: {type(err).__name__} {err}"


async def main():
    for leg in (bidi_both_ways, server_stream, client_stream, another_subject_refused, revoked_cut_off, falls_back_to_plain):
        step(leg.__name__)
        try:
            await asyncio.wait_for(leg(), LEG_TIMEOUT)
        except Exception as err:  # noqa: BLE001 - every failure ends the leg with one line
            traceback.print_exc()
            raise SystemExit(leg_error(err)) from None
    step("done")
    print("python w2s rotation legs OK", flush=True)


asyncio.run(main())
