#!/usr/bin/env python3
"""An agent's line that gives no answer brings the caller back to the assistant with a spoken word; one that is only slow
is left alone."""
import asyncio, os, sys, time, unittest
from types import SimpleNamespace as NS

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from test_press import talk
from langpack import Pack


def brain(status=None, asked_ago=0.0):
    b = talk.HubBrain(NS(hub="http://x"), None, "ops")
    b.asked = time.monotonic() - asked_ago

    async def told():
        return status
    b.status = told
    return b


class Silent(unittest.IsolatedAsyncioTestCase):
    async def why(self, b):
        return await b.silent(8, 30)

    async def test_nothing_took_the_turn(self):
        self.assertEqual(await self.why(brain(asked_ago=7)), "")
        self.assertIn("nothing took", await self.why(brain(asked_ago=9)))
        self.assertIn("nothing took", await self.why(brain({"alive": False, "pending": ["phone"]}, 9)))

    async def test_a_turn_taken_or_one_running_before_it_gets_longer(self):
        b = brain(asked_ago=9)
        b.follow({"type": "read"})
        self.assertEqual(await self.why(b), "")
        self.assertEqual(await self.why(brain({"alive": True, "owners": ["phone"]}, 9)), "")
        self.assertEqual(await self.why(brain({"alive": True, "pending": ["phone"]}, 9)), "")
        b.asked -= 30
        self.assertIn("no answer", await self.why(b))

    async def test_a_turn_left_at_its_tag_works_until_its_done(self):
        b = brain()
        b.busy, b.events = True, asyncio.Queue()
        b.events.put_nowait({"type": "tool"})
        self.assertTrue(b.working())
        b.events.put_nowait({"type": "done"})
        self.assertFalse(b.working() or b.busy)

    async def test_an_answer_or_a_tool_ends_the_wait(self):
        for kind in ("text", "tool"):
            b = brain(asked_ago=60)
            b.follow({"type": kind})
            self.assertEqual(await self.why(b), "", kind)

    async def test_an_error_counts_at_once(self):
        b = brain()
        b.follow({"type": "error", "error": "claude exited"})
        self.assertEqual(await self.why(b), "claude exited")

    async def test_a_turn_that_ends_with_no_words(self):
        for events, failed in (([], True), (["tool", "tool_done"], True), (["text"], False)):
            b = brain()
            b.unanswered = True
            for kind in [*events, "done"]:
                b.follow({"type": kind, "subtype": "success"})
            self.assertEqual(bool(await self.why(b)), failed, events)

    async def test_a_turn_they_cut_is_no_failure(self):
        b = brain()
        b.unanswered = True
        b.follow({"type": "done", "interrupted": True})
        self.assertEqual(await self.why(b), "")


class Socket:
    closed = False

    def __init__(self):
        self.sent = []

    async def send_str(self, s):
        self.sent.append(s)

    async def close(self):
        self.closed = True


def on_line(b, wait_ms=100, hold_ms=9000):
    t = talk.Talk.__new__(talk.Talk)
    t.a, t.packs, t.lang = NS(line_wait_ms=wait_ms, line_think_ms=wait_ms * 4, line_hold_ms=hold_ms), {"en": Pack("en")}, "en"
    t.home, t.said, t.told, t.shown, t.events, t.moves = [], [], [], [], [], []

    async def send(kind, text):
        t.home.append((kind, text))
    t.brain, t.who, t.brains = b, "ops", {None: NS(send=send), "ops": b}
    t.title, t.line_voices, t.line_since, t.guest, t.reply, t.knock = "Ops", {"en": "theirs"}, time.monotonic(), None, None, ""
    t.speaking = []
    t.home_lang, t.leaving, t.rate, t.history = None, False, talk.RATE, [{"role": "user", "content": "what broke?"}]
    t.talking, t.beep, t.phrases = lambda: False, lambda up: b"", lambda: []
    t.picked = lambda: {"en": "own", **t.line_voices}
    t.show = lambda **kw: t.shown.append(kw)
    t.log = lambda **kw: t.events.append(kw["event"])

    async def tts(line):
        t.said.append((line, t.voices["en"]))
        yield b"pcm"

    async def told(text):
        t.told.append(text)

    async def render(lines, idle):
        pass
    t.say, t.tts, t.turn_about, t.render = lambda *_: None, tts, told, render
    return t


class Back(unittest.IsolatedAsyncioTestCase):
    async def test_a_silent_line_comes_back_with_a_word_in_the_assistants_voice(self):
        b = brain()
        b.ws, b.busy = Socket(), True
        t = on_line(b)
        await asyncio.wait_for(t.watch_line(b), 3)
        self.assertEqual(t.said, [("Ops isn't answering, so I'm back.", "own")])
        self.assertEqual((t.who, list(t.brains), t.home), (None, [None], [("line", "")]))
        self.assertEqual((t.shown[-1]["line"], t.shown[-1]["person"], t.shown[-1]["background"]), (talk.ASSISTANT, "", ""))
        self.assertIn("what broke?", t.told[0])
        self.assertIn("nothing answered there", t.told[0])
        self.assertTrue(b.ws.closed)
        self.assertEqual(b.ws.sent, ['{"type": "interrupt"}'])

    async def test_a_line_that_answers_keeps_the_call(self):
        b = brain()
        t = on_line(b)
        watch = asyncio.create_task(t.watch_line(b))
        b.follow({"type": "text", "delta": "hi"})
        await asyncio.sleep(0.6)
        self.assertEqual((t.who, t.said, watch.done()), ("ops", [], False))
        watch.cancel()

    async def test_a_slow_first_word_gets_one_hold_line(self):
        b = brain({"alive": True, "pending": ["phone"]})
        t = on_line(b, wait_ms=1000, hold_ms=100)
        t.voices = {"en": "theirs"}
        watch = asyncio.create_task(t.watch_line(b))
        await asyncio.sleep(1.2)
        self.assertEqual((t.who, t.said), ("ops", [(t.pack.HOLD[-1], "theirs")]))
        watch.cancel()

    async def test_moving_away_ends_the_watch(self):
        b = brain()
        t = on_line(b)
        watch = asyncio.create_task(t.watch_line(b))
        t.brain = t.brains[None]
        await asyncio.wait_for(watch, 1)
        self.assertEqual(t.said, [])


class OwnLanguage(unittest.TestCase):
    def test_a_line_switches_to_its_language_and_leaving_switches_back(self):
        t = talk.Talk.__new__(talk.Talk)
        t.packs, t.lang, t.home_lang, t.log = {"tr": 1, "en": 1}, "tr", None, lambda **_: None
        for own, lang in (("en", "en"), ("en", "en"), (None, "tr"), ("en", "en"), ("xx", "tr"), (None, "tr")):
            t.speak_as(own)
            self.assertEqual(t.lang, lang, own)
        t.speak_as("en")
        t.lang = "tr"
        t.speak_as(None)
        self.assertEqual(t.lang, "tr")


if __name__ == "__main__":
    unittest.main()
