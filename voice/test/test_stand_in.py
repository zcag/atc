#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp", "numpy", "soxr"]
# ///
"""A call delta makes, through talk.py's own phone(), against a fake line, hub and voice server: whatever the assistant
does (nothing, late, in time, gone), they hear why it called, and what they answer reaches it."""
import asyncio, json, os, sys, tempfile, time, types, unittest

import numpy as np
import aiohttp
from aiohttp import web

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path[:0] = [os.path.dirname(HERE), HERE]
sys.modules.setdefault("onnxruntime", types.ModuleType("onnxruntime"))
import talk
from test_picker import Server as PickerServer

SAY = "The front door is open."
STAND_IN, PASSED_ON = talk.Pack("en", "delta", "Ada").STAND_IN, talk.Pack("en", "delta", "Ada").PASSED_ON
QUIET, SPEECH = bytes(640), np.full(320, 9000, np.int16).tobytes()


class Vad:
    def __init__(self, *_):
        pass

    def feed(self, pcm):
        return [.9 if any(pcm) else .1]

    def reset_fresh(self):
        pass


class Stt:
    """Hears `words` in whatever it is fed since the last start."""
    words = ""

    def start(self, pcm=b""):
        self.on = True

    def feed(self, pcm):
        pass

    def partial(self, lang):
        return self.words if getattr(self, "on", False) else ""

    def text(self):
        return {"en": self.partial("en")}


async def serve(routes, port=0):
    app = web.Application()
    app.add_routes(routes)
    runner = web.AppRunner(app, shutdown_timeout=.1)
    await runner.setup()
    site = web.TCPSite(runner, "127.0.0.1", port)
    await site.start()
    return runner, site._server.sockets[0].getsockname()[1]


class Hub:
    """The assistant. answer(n, text) gives (seconds until it reads message n, seconds until it writes, its text), or None
    while it is stuck."""

    def __init__(self, answer):
        self.answer, self.got, self.notes, self.interrupts, self.refuse = answer, [], [], 0, 0

    async def ws(self, req):
        ws = web.WebSocketResponse()
        await ws.prepare(req)
        async for m in ws:
            m = json.loads(m.data)
            if m["type"] == "note":
                self.notes.append(m["text"])
            elif m["type"] == "interrupt":
                self.interrupts += 1
            elif m["type"] == "message":
                if self.refuse:
                    self.refuse -= 1
                    await ws.send_json({"type": "error", "error": "restarting"})
                    continue
                self.got.append(m["text"])
                if plan := self.answer(len(self.got), m["text"]):
                    asyncio.create_task(self.reply(ws, *plan))
        return ws

    async def reply(self, ws, reads, writes, text):
        try:
            await asyncio.sleep(reads)
            await ws.send_json({"type": "read"})
            await asyncio.sleep(writes)
            await ws.send_json({"type": "text", "delta": text})
            await ws.send_json({"type": "done"})
        except ConnectionError:
            pass

    async def status(self, _):
        return web.json_response({})

    async def start(self, port=0):
        self.runner, self.port = await serve([web.get("/ws", self.ws), web.get("/status", self.status)], port)


class Call(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.dir = tempfile.mkdtemp()
        talk.SETTINGS, talk.PHRASES, talk.VOICES = (os.path.join(self.dir, n) for n in ("settings.json", "phrases", "voice.json"))
        talk.STT_URL, talk.Vad = "", Vad
        self.stt = talk.LOADED[("stt", 6)] = Stt()
        self.voice, self.runners, self.aired = "up", [], []
        runner, port = await serve([web.post("/tts", self.tts)])
        self.runners.append(runner)
        talk.TTS_URL = f"http://127.0.0.1:{port}/tts"

    async def asyncTearDown(self):
        for r in self.runners:
            await r.cleanup()

    async def tts(self, req):
        text = (await req.json())["input"]
        if self.voice == "hangs" or self.voice == "mute for the assistant" and "OPENING" in text:
            await asyncio.sleep(30)
        if self.voice == "silent":
            return web.Response(body=b"")
        return web.Response(body=np.full(16000 * 3 // 10, 3000, np.int16).tobytes())

    async def call(self, hub, script, reason="REASON", say=SAY, ring=.15, picker="", hub_up=True, more=()):
        """script: (seconds after pickup, words or None for the hang-up). Words take 0.2 s to say."""
        if hub_up:
            await hub.start()
            self.runners.append(hub.runner)
        done = asyncio.Event()

        async def line(req):
            ws = web.WebSocketResponse()
            await ws.prepare(req)
            await self.warmed.wait()
            ev = lambda **kw: ws.send_json({"via": "phone", **kw})
            await ev(event="dialing", number="1", reason=reason, say=say)
            await ev(event="state", call="offhook", precise="dialing")
            await asyncio.sleep(ring)
            if script is None:
                await ev(event="state", call="idle", precise="idle")
                return ws
            await ev(event="precise", call="offhook", precise="active", audio=True)
            start, todo = time.monotonic(), list(script)
            until = 0
            while True:
                at = time.monotonic() - start
                if todo and at >= todo[0][0]:
                    _, words = todo.pop(0)
                    if words is None:
                        break
                    self.stt.words, until = words, at + .2
                await ws.send_bytes(SPEECH if at < until else QUIET)
                await asyncio.sleep(.02)
            await ev(event="state", call="idle", precise="idle")
            async for _ in ws:
                pass
            return ws

        runner, port = await serve([web.get("/call", line)])
        self.runners.append(runner)
        self.warmed, test = asyncio.Event(), self

        class Watched(talk.Talk):
            async def warm(self):
                await super().warm()
                test.talk = self
                if test.after_warm:
                    test.after_warm()
                test.warmed.set()

            def show(self, **kw):
                if kw.get("said"):
                    test.aired.append((round(time.time() - self.answered_at, 2), kw["said"]))

        a = talk.arguments(["--url", f"ws://127.0.0.1:{port}/call", "--hub", f"http://127.0.0.1:{getattr(hub, 'port', 9)}",
                            "--lang", "en", "--assistant", "delta", "--user", "Ada", "--out", self.dir, "--picker", picker,
                            "--hold-ms", "150", "--hold-max-ms", "300", "--stand-in-ms", "800", "--pass-on-ms", "500",
                            "--end-ms", "300", "--ack-ms", "0", "--preroll", ".1", *more])
        real, talk.Talk = talk.Talk, Watched
        try:
            await asyncio.wait_for(talk.phone(a), 20)
        finally:
            talk.Talk = real
        folder = self.talk.dir
        with open(os.path.join(folder, "history.json")) as f:
            self.history = json.load(f)
        with open(os.path.join(folder, "turns.jsonl")) as f:
            self.events = [json.loads(l) for l in f]
        self.heard = [t for _, t in self.aired]
        self.spoken = [h["content"] for h in self.history if h["role"] == "assistant" and h["content"]]
        return hub

    after_warm = None

    def at(self, text):
        return next(t for t, said in self.aired if said == text)


class NeverAnswers(Call):
    async def test_they_hear_the_line_and_their_words_reach_the_assistant_at_once(self):
        hub = await self.call(Hub(lambda n, _: None), [(1.8, "I am home, it is me"), (3.6, None)])
        self.assertEqual(self.heard, ["Hello?", SAY, PASSED_ON])
        self.assertLess(self.at(SAY), 1.2)
        self.assertEqual(len(hub.got), 2)
        self.assertIn(SAY, hub.got[1])
        self.assertIn("I am home, it is me", hub.got[1])
        self.assertIn("REASON", hub.got[1])
        self.assertNotIn("half of it", hub.got[1])
        self.assertEqual(hub.interrupts, 0)
        self.assertEqual(self.spoken, [SAY])
        self.assertIn(("opening", "fallback"), [(e["event"], e.get("by")) for e in self.events])

    async def test_without_say_it_is_the_packs_line_and_the_reason_is_never_spoken(self):
        await self.call(Hub(lambda n, _: None), [(1.8, None)], say="")
        self.assertEqual(self.heard, ["Hello?", STAND_IN])
        self.assertNotIn("REASON", " ".join(self.heard))

    async def test_a_voice_server_that_hangs_leaves_the_rendered_line(self):
        self.after_warm = lambda: setattr(self, "voice", "hangs")
        await self.call(Hub(lambda n, _: None), [(1.8, None)])
        self.assertEqual(self.heard, ["Hello?", STAND_IN])

    async def test_a_voice_server_with_no_audio_leaves_the_rendered_line(self):
        self.after_warm = lambda: setattr(self, "voice", "silent")
        await self.call(Hub(lambda n, _: (0, 0, "OPENING.")), [(1.8, None)])
        self.assertEqual(self.heard, [STAND_IN])
        self.assertEqual(self.spoken, [STAND_IN])

    async def test_an_opening_written_but_never_voiced_is_no_opening(self):
        self.voice = "mute for the assistant"
        await self.call(Hub(lambda n, _: (0, 0, "OPENING.")), [(1.8, None)])
        self.assertEqual(self.heard, [SAY])
        self.assertEqual(self.spoken, [SAY])

    async def test_an_empty_opening_is_not_waited_for(self):
        await self.call(Hub(lambda n, _: (0, 0, "")), [(1, None)])
        self.assertEqual(self.heard, [SAY])
        self.assertLess(self.at(SAY), .5)

    async def test_hanging_up_right_after_the_last_word_still_delivers_it(self):
        hub = await self.call(Hub(lambda n, _: None), [(1.8, "I have it"), (2.15, None)])
        self.assertIn("I have it", " ".join(hub.got + hub.notes))

    async def test_no_words_the_assistant_hears_what_they_were_told(self):
        hub = await self.call(Hub(lambda n, _: None), [(1.8, None)])
        self.assertIn(SAY, hub.notes[-1])
        self.assertIn("REASON", hub.notes[-1])

    async def test_hanging_up_into_the_line_keeps_only_what_played(self):
        await self.call(Hub(lambda n, _: None), [(.98, None)])
        self.assertNotIn(SAY, self.spoken)

    async def test_nobody_picks_up_and_nothing_counts_as_said(self):
        await self.call(Hub(lambda n, _: (0, 0, "OPENING.")), None, ring=.5)
        self.assertEqual((self.heard, self.spoken), ([], []))


class AnswersLate(Call):
    async def test_the_late_opening_is_never_heard_and_the_answer_is(self):
        plan = lambda n, _: (1.2, .1, "OPENING.") if n == 1 else (.6, .1, "Then all is well.")
        hub = await self.call(Hub(plan), [(1.8, "it is me"), (4, None)])
        self.assertEqual([h for h in self.heard if h != PASSED_ON], ["Hello?", SAY, "Then all is well."])
        self.assertEqual(len(hub.got), 2)
        self.assertEqual(self.spoken, [SAY, "Then all is well."])

    async def test_an_opening_written_after_their_words_were_sent_is_not_taken_for_the_answer(self):
        plan = lambda n, _: (2.6, .1, "OPENING.") if n == 1 else (1.2, .1, "Then all is well.")
        await self.call(Hub(plan), [(1.8, "it is me"), (5, None)])
        self.assertEqual(self.heard, ["Hello?", SAY, PASSED_ON, "Then all is well."])


class AnswersInTime(Call):
    async def test_the_assistants_opening_and_nothing_of_the_lines(self):
        plan = lambda n, _: (0, .05, "OPENING.") if n == 1 else (0, .05, "Good.")
        hub = await self.call(Hub(plan), [(1.5, "thanks for telling me"), (3.5, None)])
        self.assertEqual(self.heard, ["OPENING.", "Good."])
        self.assertEqual(hub.got[1], "thanks for telling me")
        self.assertEqual(self.spoken, ["OPENING.", "Good."])
        self.assertEqual(hub.notes, ["[call over] " + self.talk.pack.CALL_OVER])

    async def test_between_the_hello_and_the_line_it_is_still_the_assistants(self):
        await self.call(Hub(lambda n, _: (0, .6, "OPENING.")), [(2, None)])
        self.assertEqual(self.heard, ["Hello?", "OPENING."])


class HubGone(Call):
    async def test_the_line_speaks_and_their_words_are_delivered_once_it_is_back(self):
        hub = Hub(lambda n, _: None)
        await self.call(hub, [(1.8, "I am home"), (3.2, None)], hub_up=False)
        self.assertEqual(self.heard, ["Hello?", SAY, PASSED_ON])
        a = types.SimpleNamespace(out=self.dir, line=None)
        self.assertTrue(os.path.exists(talk.owed_path(a)))
        await hub.start()
        self.runners.append(hub.runner)
        a.hub = f"http://127.0.0.1:{hub.port}"
        async with aiohttp.ClientSession() as http:
            await asyncio.wait_for(talk.pay_owed(a, http), 5)
            await asyncio.sleep(.1)
        self.assertIn("I am home", hub.notes[0])
        self.assertIn(SAY, hub.notes[0])
        self.assertFalse(os.path.exists(talk.owed_path(a)))

    async def test_a_refused_message_is_sent_again(self):
        hub = Hub(lambda n, _: (0, 0, "Good."))
        hub.refuse = 1
        await self.call(hub, [(1.7, "it is me"), (4, None)])
        self.assertIn("it is me", hub.got[-1])
        self.assertEqual(self.heard[-1], "Good.")


class PickerOpening(Call):
    async def asyncSetUp(self):
        await super().asyncSetUp()
        self.srv = PickerServer()
        self.srv.text = "Hi Ada, it's delta. The door has been open for ten minutes."
        self.url = await self.srv.start()
        self.runners.append(self.srv.runner)

    async def test_the_reason_reaches_it_so_the_opening_waits_for_no_one(self):
        hub = await self.call(Hub(lambda n, _: None), [(1.4, "it is me"), (3.4, None)], ring=.4, picker=self.url, more=["--picker-opening"])
        self.assertIn("REASON", json.dumps(self.srv.asked))
        self.assertEqual(self.heard, [self.srv.text, PASSED_ON])
        self.assertEqual(len(hub.got), 1)
        self.assertIn(self.srv.text, hub.got[0])
        self.assertEqual(self.spoken, [self.srv.text])

    async def test_off_by_default_so_the_opening_is_the_assistants(self):
        await self.call(Hub(lambda n, _: (0, .05, "OPENING.")), [(1.4, None)], ring=.4, picker=self.url)
        self.assertEqual(self.heard, ["OPENING."])


if __name__ == "__main__":
    unittest.main()
