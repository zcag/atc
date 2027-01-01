#!/usr/bin/env python3
"""--back-min: a call soon after the last one gets the short greetings in turn, guests and late calls the full one.
--bye-wait-ms: after delta's goodbye it waits for theirs, and words that are more than a goodbye keep the call.
A call delta makes: when none of the opening is ready by release, a short «Alo?» answers them at once."""
import asyncio, json, os, sys, tempfile, time, unittest
from types import SimpleNamespace as NS

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from clock import Clocked
from test_press import talk
from langpack import Pack


def caller(out, ended_ago=None, guest=None, back_min=15):
    if ended_ago is not None:
        with open(os.path.join(out, "last-call.json"), "w") as f:
            json.dump({"end": time.time() - ended_ago}, f)
    t = talk.Talk.__new__(talk.Talk)
    t.a, t.guest, t.first = NS(back_min=back_min, out=out), guest, Pack("tr", "delta", "Ada")
    return t


class BackGreeting(unittest.TestCase):
    def test_soon_after_gets_the_short_ones_in_turn(self):
        out = tempfile.mkdtemp()
        got = [caller(out, 60).back_greeting() for _ in range(7)]
        lines = Pack("tr", "delta", "Ada").GREETING_BACK
        self.assertEqual(got, lines + lines[:1])
        self.assertIn("Efendim Ada.", got)

    def test_later_or_first_gets_a_casual_one(self):
        him = Pack("tr", "delta", "Ada").GREETING_HIM
        self.assertEqual(caller(tempfile.mkdtemp(), 20 * 60).back_greeting(), him[0])
        self.assertEqual(caller(tempfile.mkdtemp()).back_greeting(), him[0])
        self.assertEqual(him[0], "Selam Ada.")

    def test_guests_and_off_get_the_full_one(self):
        out = tempfile.mkdtemp()
        talk.GUESTS = os.path.join(out, "guests")
        self.assertIsNone(caller(out, 60, guest="pat").back_greeting())
        self.assertIsNone(caller(out, 60, back_min=0).back_greeting())

    def test_a_guest_with_a_name_is_greeted_by_it(self):
        out = tempfile.mkdtemp()
        talk.GUESTS = os.path.join(out, "guests")
        with open(talk.GUESTS, "w") as f:
            f.write("# atc's WhatsApp guests\npat 12025550121 Pat Lee\nsam 12025550122\n")
        self.assertEqual(talk.guest_of("+1 202 555 0121"), "pat")
        self.assertEqual(talk.guest_of("12025550122"), "sam")
        self.assertEqual(caller(out, guest="pat").back_greeting(), "Alo, merhaba Pat Lee, ben delta.")
        self.assertIsNone(caller(out, guest="sam").back_greeting())


def leaving(wait_ms):
    t = talk.Talk.__new__(talk.Talk)
    t.a, t.packs, t.lang = NS(bye_wait_ms=wait_ms, barge_words=3), {"tr": Pack("tr")}, "tr"
    t.in_speech, t.last_heard, t.bye_waiting = False, 0.0, False
    return t


class ByeWait(Clocked):
    STEP = 0.051

    async def test_hangs_up_after_the_wait_when_they_say_nothing(self):
        t, start = leaving(300), time.monotonic()
        await t.bye_wait()
        self.assertAlmostEqual(time.monotonic() - start, 0.3, delta=self.STEP)
        self.assertFalse(t.bye_waiting)

    async def test_waits_for_their_goodbye_to_end(self):
        t, start = leaving(300), time.monotonic()

        async def they_say_bye():
            await asyncio.sleep(0.1)
            t.in_speech, t.last_heard = True, time.monotonic()
            await asyncio.sleep(0.6)
            t.in_speech, t.last_heard = False, time.monotonic()
        asyncio.create_task(they_say_bye())
        await t.bye_wait()
        self.assertAlmostEqual(time.monotonic() - start, 1.2, delta=self.STEP)

    async def test_off_is_the_old_half_second(self):
        t, start = leaving(0), time.monotonic()
        await t.bye_wait()
        self.assertAlmostEqual(time.monotonic() - start, 0.5, delta=self.STEP)

    def test_a_goodbye_is_not_more(self):
        t = leaving(2500)
        for heard in ("görüşürüz", "tamam görüşürüz kolay gelsin", "sağ ol teşekkürler hadi iyi akşamlar", "tamam kapatabilirsin"):
            self.assertFalse(t.more_than_bye(heard), heard)
        self.assertTrue(t.more_than_bye("bi de şunu sormak istiyordum"))

    def test_asking_again_to_hang_up_is_a_goodbye(self):
        t = leaving(2500)
        self.assertFalse(t.more_than_bye("Yine kapatamadın, bir problem var galiba, bir şey çalışmıyor"))
        self.assertTrue(t.more_than_bye("kapatma, bi de şunu soracaktım"))

    async def test_no_wait_when_they_asked_for_it(self):
        t, start = leaving(2500), time.monotonic()
        await t.bye_wait(asked=True)
        self.assertAlmostEqual(time.monotonic() - start, 0.5, delta=self.STEP)


class Brain:
    def __init__(self, events):
        self.events, self.taken, self.interrupted = events, 0, False

    async def turn(self, _):
        for e in self.events:
            self.taken += 1
            yield e
        await asyncio.Event().wait()

    def interrupt(self):
        self.interrupted = True


def replying(events, wait_ms=0):
    t = leaving(wait_ms)
    t.a.ack_ms = 0
    t.brain, t.hangup, t.picker = Brain(events), talk.hangup_tags(t.packs), None
    t.commit, t.may_speak = asyncio.Event(), asyncio.Event()
    t.commit.set(), t.may_speak.set()
    t.checked, t.history, t.speaking, t.said = [], [], [], []
    t.unfinished = t.opened = t.heard = None
    t.on_screen, t.cut, t.moving, t.opening, t.holding, t.leaving = False, False, True, False, False, False
    t.line_check, t.rate, t.app, t.a.prebuffer, t.a.topic_pause_ms, t.a.chunk_sentences = lambda _: False, talk.RATE, False, 0, 0, 2
    t.show = t.revoice = lambda **kw: None
    t.log, t.cmds = lambda **kw: None, []

    async def speak_all(sentence, rate):
        t.said.append(sentence)
        yield b""
    t.tts, t.queue = speak_all, lambda item, pcm=b"", last=False, rate=None: last and t.speaking.remove(item)

    async def send_cmd(c):
        t.cmds.append(c)
    t.send_cmd = send_cmd

    async def nothing():
        await asyncio.Event().wait()
    t.hold_on = nothing
    return t


class HangUp(unittest.IsolatedAsyncioTestCase):
    async def run_reply(self, t, text="Tamam, kapat"):
        await asyncio.wait_for(t.respond_claude(text, {}, lambda _: None), 3)

    async def test_hangs_up_when_the_goodbye_is_said_though_tools_follow(self):
        t = replying([("text", "Tamamdır, WhatsApp'tan yazarım. Görüşürüz.\n\n[KAPAT]"), ("tool", "Bash"), ("tool_done", ""), ("tool", "Bash")])
        await self.run_reply(t)
        self.assertEqual(t.cmds, [{"cmd": "hangup"}])
        self.assertEqual(t.said, ["Tamamdır, WhatsApp'tan yazarım.", "Görüşürüz."])
        self.assertEqual(t.brain.taken, 1)
        self.assertFalse(t.brain.interrupted)

    async def test_the_line_moves_when_the_words_are_said_though_work_follows(self):
        t = replying([("text", "Tamam, bağlıyorum. [LI"), ("text", "NE:@ops] Sonra bakarım."), ("tool", "Bash")])
        t.moves = []
        t.ask_line = t.moves.append
        await self.run_reply(t, "Ops'a bağla")
        self.assertEqual((t.moves, t.said, t.cmds), (["ops"], ["Tamam, bağlıyorum."], []))
        self.assertEqual((t.brain.taken, t.brain.interrupted), (2, False))

    async def test_a_voice_picked_mid_reply_speaks_the_rest_of_it(self):
        t = replying([("text", "Bakıyorum şimdi hemen. "), ("tool", "Bash"), ("tool_done", ""), ("text", "Nasıl, böyle daha mı iyi? "), ("text", "[KAPAT]"), ("tool", "Bash")])
        now = {"tr": "old"}
        t.voices, t.render_after, t.cache, t.a.lang, by = dict(now), 0, {"a filler": b"old"}, "tr", []
        t.picked, t.revoice, t.phrases = lambda: dict(now), lambda: talk.Talk.revoice(t), lambda: []

        async def tts(sentence, rate):
            by.append(t.voices["tr"])
            now["tr"] = "new"
            yield b""
        t.tts = tts
        await self.run_reply(t)
        self.assertEqual((by, t.cache), (["old", "new"], {}))
        self.assertGreater(t.render_after, time.monotonic() + 50)

    async def test_words_added_to_ones_on_screen_take_their_place(self):
        t, shown = replying([("text", "Tamam. [KAPAT]")]), []
        t.show = lambda **kw: shown.append(kw)
        for text in ("Şuna", "Şuna bak"):
            t.moving = False
            await self.run_reply(t, text)
        self.assertEqual([(s["you"], s["again"]) for s in shown if "you" in s], [("Şuna", False), ("Şuna bak", True)])

    async def test_a_reply_without_the_tag_keeps_the_call(self):
        t = replying([("text", "Bakıyorum."), ("tool", "Bash")])
        with self.assertRaises(TimeoutError):
            await asyncio.wait_for(t.respond_claude("Şuna bak", {}, lambda _: None), 0.3)
        self.assertEqual(t.cmds, [])



class CalloutHello(unittest.IsolatedAsyncioTestCase):
    def callout(self, ready):
        t = talk.Talk.__new__(talk.Talk)
        t.a, t.lang, t.packs = NS(hold_ms=60, hold_max_ms=200), "tr", {"tr": Pack("tr", "delta", "Ada")}
        t.holding, t.opening, t.in_speech, t.discard, t.canned_at = True, True, False, False, 0.0
        t.speaking = [["Selam Ada, ben delta.", 0, False, b""]] if ready else []
        t.cache, t.said, t.events = {"Alo?": b"x"}, [], []
        t.say = lambda text, _: t.said.append(text)
        t.log = lambda **kw: t.events.append(kw)
        return t

    async def test_an_opening_not_ready_gets_alo_at_once(self):
        t = self.callout(ready=False)
        await t.release()
        self.assertEqual(t.said, ["Alo?"])
        self.assertEqual(t.events[-1]["hello"], "Alo?")

    async def test_a_ready_opening_plays_alone(self):
        t = self.callout(ready=True)
        await t.release()
        self.assertEqual(t.said, [])

    async def test_nothing_rendered_means_nothing_said(self):
        t = self.callout(ready=False)
        t.cache = {}
        await t.release()
        self.assertEqual(t.said, [])



class GreetWait(Clocked):
    """The greeting waits for the far end's first sound on every line: the app's audio path comes up about a second
    after the call is answered, and a greeting sent before that lost its first word."""
    STEP = 0.021

    def answering(self, app):
        t = talk.Talk.__new__(talk.Talk)
        t.a, t.app, t.line_up, t.who = NS(greet_wait_ms=600, greet_wait_app_ms=300), app, False, None
        t.hello, t.said, t.events = ("Selam Ada.", b"x"), [], []
        t.say = lambda text, _: t.said.append((text, time.monotonic()))
        t.log = lambda **kw: t.events.append(kw)
        return t

    async def test_the_app_line_waits_for_the_phone_audio(self):
        t, start = self.answering(app=True), time.monotonic()

        async def path_up():
            await asyncio.sleep(0.15)
            t.line_up = True
        asyncio.create_task(path_up())
        await t.greet()
        self.assertEqual(t.said[0][0], "Selam Ada.")
        self.assertAlmostEqual(t.said[0][1] - start, 0.15, delta=self.STEP)
        self.assertTrue(t.events[-1]["line_up"])

    async def test_a_silent_app_mic_gives_up_at_its_own_cap(self):
        t, start = self.answering(app=True), time.monotonic()
        await t.greet()
        self.assertAlmostEqual(t.said[0][1] - start, 0.3, delta=self.STEP)
        self.assertFalse(t.events[-1]["line_up"])

    async def test_a_phone_line_keeps_the_longer_cap(self):
        t, start = self.answering(app=False), time.monotonic()
        await t.greet()
        self.assertAlmostEqual(t.said[0][1] - start, 0.6, delta=self.STEP)

    async def test_a_line_already_up_greets_at_once(self):
        t = self.answering(app=True)
        t.line_up = True
        await t.greet()
        self.assertEqual(t.events[-1]["waited_ms"], 0)


class LocalOpening(unittest.IsolatedAsyncioTestCase):
    """A call to the user opens with the picker's line, voiced while it rings; anything short of that is the
    assistant's opening, as before."""

    def callout(self, line, pcm=b"x", up=True):
        t = talk.Talk.__new__(talk.Talk)
        t.lang, t.packs, t.first = "tr", {"tr": Pack("tr", "delta", "Ada")}, None
        t.history, t.said, t.events, t.asked, t.opened = [], [], [], [], None
        t.say = lambda text, _: t.said.append(text)
        t.log = lambda **kw: t.events.append(kw)

        async def check(_):
            return up

        async def opening(_, reason):
            if isinstance(line, Exception):
                raise line
            return line
        t.picker = NS(check=check, opening=opening)

        async def tts(_):
            if isinstance(pcm, Exception):
                raise pcm
            yield pcm
        t.tts = tts

        async def respond(utt, ended, text):
            t.asked.append(text)
        t.respond = respond
        return t

    async def test_a_voiced_line_opens_and_the_assistant_hears_it_with_his_reply(self):
        t = self.callout("Selam Ada, ben delta. Test için aradım.")
        await t.open_locally("test", "[OUTBOUND]")
        self.assertEqual((t.said, t.asked, t.opened), (["Selam Ada, ben delta. Test için aradım."], [], "Selam Ada, ben delta. Test için aradım."))
        self.assertIn("«Selam Ada, ben delta. Test için aradım.» dedin", talk.fill(t.pack.OPENED, said=t.opened, text="Alo"))

    async def test_anything_short_of_a_voiced_line_is_the_assistants_opening(self):
        for t in (self.callout(talk.FALLBACK), self.callout("Selam Ada.", pcm=b""), self.callout("Selam Ada.", up=False),
                  self.callout("Selam Ada.", pcm=RuntimeError("tts down"))):
            await t.open_locally("test", "[OUTBOUND]")
            self.assertEqual((t.said, t.asked, t.opened), ([], ["[OUTBOUND]"], None))


if __name__ == "__main__":
    unittest.main()
