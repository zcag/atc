#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp"]
# ///
"""The phone's audio stream is opened through an adb forward that anything else on the machine can remove (`adb forward
--remove-all` is host-wide): opening it makes the forward again first, and a stream that still can't open leaves the line
ready to try on the next call instead of refusing every call after it."""
import asyncio, os, socket, sys, tempfile, unittest

VOICE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, VOICE)
os.environ.update(DELTA_CALL_BRIDGE="0", TALK_STATE=tempfile.mkdtemp())
import call


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Pump(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        call.AUDIO_PORT = free_port()
        call.audio.clear()
        self.sent, self.forwards, self.phone = [], [], None
        async def broadcast(msg, line):
            self.sent.append(msg)
        call.broadcast = broadcast

    async def asyncTearDown(self):
        if self.phone:
            self.phone.close()
            await self.phone.wait_closed()

    async def fake_adb(self, *args):
        self.forwards.append(args)
        if args[:2] == ("forward", f"tcp:{call.AUDIO_PORT}") and not self.phone:
            async def speak(r, w):
                w.write(b"\1" * 640)
                await w.drain()
                w.close()
            self.phone = await asyncio.start_server(speak, "127.0.0.1", call.AUDIO_PORT)
        return ""

    async def test_forward_removed_since_the_bridge_started(self):
        call.adb = self.fake_adb
        await asyncio.wait_for(call.pump(), 2)
        self.assertIn(("forward", f"tcp:{call.AUDIO_PORT}", "localabstract:delta-call-audio"), self.forwards)
        self.assertIn(b"\1" * 640, self.sent)
        self.assertEqual(call.audio, {})

    async def test_no_stream_leaves_the_next_call_free_to_open_one(self):
        async def no_adb(*args):
            return "error: device not found"
        call.adb = no_adb
        await asyncio.wait_for(call.pump(), 2)
        self.assertEqual(call.audio, {})
        self.assertTrue(any(isinstance(m, dict) and m.get("event") == "error" for m in self.sent))
        call.adb = self.fake_adb
        await asyncio.wait_for(call.pump(), 2)
        self.assertIn(b"\1" * 640, self.sent)


if __name__ == "__main__":
    unittest.main()
