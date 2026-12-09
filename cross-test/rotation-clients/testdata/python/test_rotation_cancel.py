# Copyright (c) 2026 Jody Scott
# SPDX-License-Identifier: Apache-2.0

"""Run against the generated rotation module: python test_rotation_cancel.py PATH."""

import asyncio
import importlib.util
import sys
import unittest

spec = importlib.util.spec_from_file_location("rotation", sys.argv.pop())
rotation = importlib.util.module_from_spec(spec)
spec.loader.exec_module(rotation)


class Call:
    def __init__(self):
        self.cancelled = False

    def cancel(self):
        self.cancelled = True


class Channel:
    def stream_stream(self, path):
        return None


class RotationCancelTest(unittest.IsolatedAsyncioTestCase):
    async def test_cancel_with_full_receive_buffer_releases_call(self):
        stream = rotation.RotatingStream(Channel(), "/test", bytes, bytes, [], lambda: "")
        call = Call()
        stream._send_leg = stream._read_leg = rotation._Leg(call, 100)
        for i in range(rotation._BUFFER):
            stream._items.put_nowait(i)
        stream.cancel()
        await asyncio.sleep(0.05)
        self.assertTrue(call.cancelled)
        self.assertFalse(stream._tasks, "cancellation must finish even if the receive buffer is full")

    async def test_cancel_releases_pump_blocked_on_full_buffer(self):
        class StreamingCall(Call):
            async def read(self):
                return rotation.encode_envelope(payload=b"tick")

        stream = rotation.RotatingStream(Channel(), "/test", bytes, bytes, [], lambda: "")
        call = StreamingCall()
        stream._start(rotation._Leg(call, 100))
        await asyncio.sleep(0)
        self.assertTrue(stream._items.full())
        stream.cancel()
        await asyncio.sleep(0.05)
        self.assertTrue(call.cancelled)
        self.assertFalse(stream._tasks)

        for _ in range(rotation._BUFFER):
            self.assertEqual(await stream.__anext__(), b"tick")
        for _ in range(2):
            with self.assertRaises(rotation.RotationError) as ended:
                await asyncio.wait_for(stream.__anext__(), 1)
            self.assertEqual(ended.exception.code(), rotation.grpc.StatusCode.CANCELLED)


if __name__ == "__main__":
    unittest.main()
