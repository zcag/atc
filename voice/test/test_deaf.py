#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp"]
# ///
"""The phone line must notice when it no longer hears the phone. Against a fake bridge: a call whose events were lost is
picked up from the next pong, a bridge that stops answering or says its listener is deaf is not "up" and refuses a dial,
and a silent one is stopped so a new one starts, except while a call's audio still flows. The phone's own half is
bridge_on_phone.py."""
import asyncio, json, os, sys, tempfile, unittest

VOICE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, VOICE)
os.environ.update(DELTA_CALL_BRIDGE="0", DELTA_CALL_DIAL_ALLOW="5550100", TALK_STATE=tempfile.mkdtemp())
import call

call.PING_S = .02


class Proc:
    returncode, stopped = None, False

    def terminate(self):
        self.stopped = True


class Deaf(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.phone = {"call": "idle", "precise": "idle", "listening": True}
        self.answers, self.commands, self.events, self.proc, self.w = True, [], [], Proc(), None

        async def bridge(r, w):
            self.w = w
            async for line in r:
                msg = json.loads(line)
                if msg["cmd"] != "ping":
                    self.commands.append(msg)
                elif self.answers:
                    self.send(event="pong")
        self.server = await asyncio.start_server(bridge, "127.0.0.1", 0)
        call.CONTROL_PORT = self.server.sockets[0].getsockname()[1]

        async def broadcast(msg, line):
            self.events.append(dict(msg))
        call.broadcast = broadcast
        call.audio.clear(), call.call.clear(), call.other.clear(), call.wa.clear(), call.foreign.update(on=False)
        call.heard.update(unanswered=0, call="idle", precise="idle")
        call.status.update(bridge="starting", call="idle", precise="idle", number=None, audio=False)
        self.minder = asyncio.create_task(call.mind_bridge(self.proc))
        await self.until(lambda: call.status["bridge"] == "up")

    async def asyncTearDown(self):
        self.minder.cancel()
        await asyncio.gather(self.minder, return_exceptions=True)
        self.server.close()

    def send(self, **event):
        self.w.write((json.dumps({**self.phone, **event}) + "\n").encode())

    async def until(self, true, s=2):
        async with asyncio.timeout(s):
            while not true():
                await asyncio.sleep(.005)

    def seen(self, kind):
        return [(e["call"], e["precise"]) for e in self.events if e.get("event") == kind]

    async def test_a_call_whose_events_were_lost(self):
        await call.command({"cmd": "dial", "number": "5550100", "via": "phone"}, "device")
        self.phone.update(call="offhook", precise="alerting")
        await self.until(lambda: call.status["precise"] == "alerting")
        self.phone.update(precise="active")
        await self.until(lambda: call.status["precise"] == "active")
        self.assertTrue(call.call["answered"])
        self.phone.update(call="idle", precise="idle")
        await self.until(lambda: call.status["call"] == "idle")
        self.assertEqual(self.seen("state"), [("offhook", "alerting"), ("idle", "idle")])
        self.assertEqual(self.seen("precise"), [("offhook", "active")])

    async def test_events_that_arrive_are_not_repeated(self):
        self.phone.update(call="offhook", precise="dialing")
        self.send(event="state")
        await asyncio.sleep(.2)
        self.assertEqual(self.seen("state"), [("offhook", "dialing")])
        self.assertEqual(self.seen("pong"), [])

    async def test_a_second_ringing_call_stays_held_back(self):
        self.phone.update(call="offhook", precise="active")
        self.send(event="state")
        self.phone.update(call="ringing")
        self.send(event="state")
        await asyncio.sleep(.2)
        self.assertEqual(call.status["call"], "offhook")
        self.assertEqual(self.seen("state"), [("offhook", "active")])

    async def test_another_apps_call_is_not_the_lines(self):
        self.phone.update(call="offhook")
        self.send(event="state")
        self.send(event="voip")
        self.w.write(b'{"event": "error", "error": "tap"}\n')
        await asyncio.sleep(.1)
        self.assertEqual(call.status["call"], "idle")
        self.phone.update(call="idle")
        self.send(event="state")
        await asyncio.sleep(.1)
        self.assertEqual(self.seen("state") + self.seen("voip"), [])
        self.phone.update(call="offhook", precise="dialing", number="5550100")
        self.send(event="state")
        await self.until(lambda: self.seen("state") == [("offhook", "dialing")])

    async def test_a_phone_call_whose_phase_comes_late(self):
        self.phone.update(call="offhook")
        self.send(event="state")
        self.phone.update(precise="dialing")
        self.send(event="precise")
        await self.until(lambda: self.seen("state") == [("offhook", "dialing")])

    async def test_a_whatsapp_dial_over_a_held_call_still_ends(self):
        self.phone.update(call="offhook")
        self.send(event="state")
        await self.until(lambda: call.foreign["on"])
        call.wa["phase"] = "active"
        call.status.update(call="offhook", precise="active")
        self.phone.update(call="idle")
        self.send(event="state")
        await self.until(lambda: call.status["call"] == "idle" and not call.wa)

    async def test_a_silent_bridge_is_stopped(self):
        self.answers = False
        await self.until(lambda: self.proc.stopped)
        self.assertEqual([e["bridge"] for e in self.events if e["event"] == "bridge"], ["up", "deaf", "down"])
        self.assertIn("error", await call.command({"cmd": "dial", "number": "5550100", "via": "phone"}, "device"))

    async def test_a_silent_bridge_with_audio_is_left_alone(self):
        call.audio["w"] = self.w
        self.answers = False
        await self.until(lambda: call.status["bridge"] == "deaf")
        await asyncio.sleep(.1)
        self.assertFalse(self.proc.stopped)
        self.answers = True
        await self.until(lambda: call.status["bridge"] == "up")

    async def test_a_deaf_listener_refuses_a_dial(self):
        self.phone["listening"] = False
        await self.until(lambda: call.status["bridge"] == "deaf")
        r = await call.command({"cmd": "dial", "number": "5550100", "via": "phone"}, "device")
        self.assertEqual(r["event"], "error")
        self.assertEqual(self.commands, [])

    async def test_a_broken_reader_starts_the_bridge_again(self):
        self.w.write(b"not json\n")
        await self.until(lambda: self.proc.stopped)


if __name__ == "__main__":
    unittest.main()
