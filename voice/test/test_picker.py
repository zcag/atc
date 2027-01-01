#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp"]
# ///
"""The picker against a fake llama.cpp server: a good answer picks from the right kind, and a server that is down,
slow, broken or answering nonsense only ever gives FALLBACK (the old rules), never an error and never a wait past
its deadline; two misses turn it off for the call. Wording rotates within a kind and keeps its habits."""
import asyncio, json, math, os, random, sys, tempfile, unittest

import aiohttp
from aiohttp import web

VOICE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, VOICE)
from langpack import Pack
from picker import FALLBACK, Picker, Wording, bank_lines, spoken_title


class Server:
    """mode: ok (answers with self.answer), slow, error (500), junk (not JSON), down (not started)."""

    def __init__(self):
        self.mode, self.answer, self.second, self.text, self.asked = "ok", "A", "B", "Maillerine bakıyorum.", []

    async def chat(self, req):
        body = await req.json()
        self.asked.append(body)
        if self.mode == "slow":
            await asyncio.sleep(1)
        if self.mode == "error":
            return web.Response(status=500)
        if self.mode == "junk":
            return web.Response(text="<html>", content_type="text/html")
        if "grammar" in body:
            out = {"choices": [{"message": {"content": self.answer}, "logprobs": {"content": [
                {"top_logprobs": [{"token": self.answer, "logprob": math.log(0.9)}, {"token": self.second, "logprob": math.log(0.1)}]}]}}]}
        else:
            out = {"choices": [{"message": {"content": self.text}}]}
        return web.json_response(out)

    async def health(self, req):
        if self.mode == "slow":
            await asyncio.sleep(1)
        return web.json_response({"status": "ok"})

    async def start(self):
        app = web.Application()
        app.router.add_post("/v1/chat/completions", self.chat)
        app.router.add_get("/health", self.health)
        self.runner = web.AppRunner(app)
        await self.runner.setup()
        site = web.TCPSite(self.runner, "127.0.0.1", 0)
        await site.start()
        return f"http://127.0.0.1:{site._server.sockets[0].getsockname()[1]}"


class Rig(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        self.srv, self.dir = Server(), tempfile.mkdtemp()
        self.url = await self.srv.start()
        self.http = aiohttp.ClientSession()
        self.logged = []
        self.pack = Pack("tr")
        self.picker = Picker(self.url, self.http, lambda **kw: self.logged.append(kw),
                             Wording(os.path.join(self.dir, "said.json"), random.Random(1)), ("delta", "Ali"),
                             deadline_ms=30000, greet_ms=30000, tool_ms=30000, opening_ms=30000)

    async def asyncTearDown(self):
        await self.http.close()
        await self.srv.runner.cleanup()


class Picks(Rig):
    async def test_a_kind_gives_one_of_its_wordings(self):
        line = await self.picker.filler(self.pack, "", "Maillerime bakar mısın?", lambda t: True)
        self.assertIn(line, [t for t, _ in self.pack.PICK_FILLERS[0][1]])

    async def test_none_is_silence(self):
        self.srv.answer = "F"
        self.assertIsNone(await self.picker.filler(self.pack, "", "Evet", lambda t: True))

    async def test_a_kind_with_nothing_rendered_falls_back(self):
        self.assertIs(await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: False), FALLBACK)

    async def test_slow_is_a_miss_within_the_deadline(self):
        self.srv.mode, self.picker.deadline = "slow", 0.3
        self.assertIs(await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True), FALLBACK)
        self.assertEqual(self.logged[-1]["why"], "late")

    async def test_two_misses_turn_it_off_for_the_call(self):
        self.srv.mode = "error"
        for _ in range(2):
            self.assertIs(await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True), FALLBACK)
        self.assertTrue(self.picker.off)
        self.srv.mode, n = "ok", len(self.srv.asked)
        self.assertIs(await self.picker.greeting(self.pack, "Time: 09:00", lambda t: True), FALLBACK)
        self.assertEqual(len(self.srv.asked), n, "asked the server while off")

    async def test_a_good_answer_resets_the_misses(self):
        self.srv.mode = "error"
        await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True)
        self.srv.mode = "ok"
        await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True)
        self.srv.mode = "error"
        await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True)
        self.assertFalse(self.picker.off)

    async def test_junk_and_a_letter_out_of_range_fall_back(self):
        self.srv.mode = "junk"
        self.assertIs(await self.picker.filler(self.pack, "", "Bakar mısın?", lambda t: True), FALLBACK)
        self.srv.mode, self.srv.answer, self.srv.second = "ok", "Z", "Y"
        self.assertIs(await self.picker.greeting(self.pack, "Time: 09:00", lambda t: True), FALLBACK)

    async def test_down_is_off_at_the_start_of_the_call(self):
        dead = Picker("http://127.0.0.1:9", self.http, lambda **kw: None, Wording(os.path.join(self.dir, "x.json")), ("d", "c"))
        self.assertFalse(await dead.check())
        self.assertIs(await dead.filler(self.pack, "", "Bakar mısın?", lambda t: True), FALLBACK)

    async def test_a_server_slow_to_say_it_is_up_is_off_too(self):
        self.srv.mode = "slow"
        self.assertFalse(await self.picker.check())
        self.assertIn("Timeout", self.logged[-1]["why"])

    async def test_a_bug_inside_is_a_fallback_not_an_error(self):
        broken = Pack("tr")
        broken.PICK_FILLERS = None
        self.assertIs(await self.picker.filler(broken, "", "Bakar mısın?", lambda t: True), FALLBACK)


class ToolLines(Rig):
    async def test_a_written_line_passes(self):
        line = await self.picker.tool_line(self.pack, "Bash", '{"description": "Inbox status"}', "Maillerime bak", [])
        self.assertEqual(line, "Maillerine bakıyorum.")

    async def test_housekeeping_tools_get_no_line_and_no_request(self):
        self.assertIsNone(await self.picker.tool_line(self.pack, "ToolSearch", "{}", "", []))
        self.assertEqual(self.srv.asked, [])

    async def test_the_model_is_never_asked_without_something_to_go_by(self):
        for tool, given in (("Bash", ""), ("Bash", '{"command": "cd ~/x && grep -rn foo .'), ("mcp__mail__send", "")):
            self.assertIs(await self.picker.tool_line(self.pack, tool, given, "Bana hatırlat", []), FALLBACK, tool)
        self.assertEqual(self.srv.asked, [])
        self.assertFalse(self.picker.off)

    async def test_a_long_commands_description_reaches_the_model_and_the_command_does_not(self):
        await self.picker.tool_line(self.pack, "Bash", json.dumps({"command": "echo " + "x" * 900, "description": 'Say "hi"'}), "", [])
        asked = self.srv.asked[0]["messages"][1]["content"]
        self.assertIn('"Say \\"hi\\""', asked)
        self.assertNotIn("xxx", asked)

    async def test_none_is_no_line(self):
        self.srv.text = "NONE"
        self.assertIsNone(await self.picker.tool_line(self.pack, "ToolSearch2", "{}", "", []))

    async def test_rejected_lines_fall_back(self):
        for bad in ("cd ~/proj/atc && make", "Session 86f96cd1'e bakıyorum.", "Shopping ajanına yazıyorum.",
                    "Bu çok uzun bir cümle ve hiç bitmiyor gibi duruyor, gerçekten öyle", ""):
            self.srv.text = bad
            self.assertIs(await self.picker.tool_line(self.pack, "Bash", '{"description": "x"}', "", []), FALLBACK, bad)
            self.picker.misses = 0

    async def test_simdi_is_dropped_not_the_line(self):
        for said, want in (("Takipçiye bakıyorum şimdi.", "Takipçiye bakıyorum."), ("Şimdi maillerine bakıyorum.", "Maillerine bakıyorum.")):
            self.srv.text = said
            self.assertEqual(await self.picker.tool_line(self.pack, "Bash", '{"description": "x"}', "", []), want)

    async def test_a_repeat_falls_back(self):
        self.assertIs(await self.picker.tool_line(self.pack, "Bash", '{"description": "x"}', "", ["Maillerine bakıyorum."]), FALLBACK)


class SessionLines(Rig):
    """atc's own tools: the target's title or no name at all, and no model that could pick another one."""

    async def line(self, tool, given, title="", said=()):
        got = await self.picker.tool_line(self.pack, f"mcp__atc__{tool}", given, "Bahçeye de yaz", list(said), title)
        self.assertEqual(self.srv.asked, [])
        return got

    async def test_an_evening_of_sends_each_names_its_own_target(self):
        for ref, title, want in (
            ("@ops", "Ops", "Ops session'ına yazıyorum."),
            ("0c1d2e3f", "garden's new gate and path (instead of stairs)", "Garden's new gate and path session'ına yazıyorum."),
            ("1a2b3c4d", "chess: weekly puzzle mail, streaks and themes", "Chess: weekly puzzle mail session'ına yazıyorum."),
            ("@garden", "Garden", "Garden session'ına yazıyorum."),
        ):
            self.assertEqual(await self.line("send", '{"session": "%s", "text": "On' % ref, title), want)

    async def test_a_target_nobody_could_place_is_not_named(self):
        self.assertEqual(await self.line("send", '{"session": "0c1d2e3f", "text": "'), "Session'a yazıyorum.")

    async def test_an_input_that_is_not_in_yet_says_nothing(self):
        self.assertIsNone(await self.line("send", ""))

    async def test_a_repeat_or_a_tool_without_a_line_says_nothing(self):
        self.assertIsNone(await self.line("send", '{"session": "@ops"', "Ops", ["Ops session'ına yazıyorum."]))
        self.assertIsNone(await self.line("send", '{"session": "0c1d2e3f"', "chess: themes", ["Chess: themes session'ına yazıyorum."]))
        self.assertIsNone(await self.line("report", "{}"))

    async def test_the_other_tools(self):
        for tool, title, want in (("read", "Ops", "Ops session'ına bakıyorum."), ("start", "", "Yeni bir session açıyorum."),
                                  ("wait", "Ops", "Ops session'ından cevap bekliyorum."), ("later", "", "Listene ekliyorum.")):
            self.assertEqual(await self.line(tool, "{", title), want)

    def test_a_title_is_cut_never_reworded(self):
        for title, want in (("jev-usage-lookup", "jev usage lookup"), ("The second chart on a page: give it an axis", "The second chart on a page"),
                            ("QA", "QA"), ("", ""), ("Search drops the last letter when typing fast", "Search drops the last letter when")):
            self.assertEqual(spoken_title(title), want)


class Openings(Rig):
    async def test_an_opening_with_his_name_passes(self):
        self.srv.text = "Selam Ali, ben delta. Düzeltme canlıya çıktı, test için aradım."
        self.assertEqual(await self.picker.opening(self.pack, "the fix is live, call him to test"), self.srv.text)

    async def test_without_his_name_or_with_code_or_ajan_it_falls_back(self):
        for bad in ("Selam, ben delta. Test için aradım.", "Selam Ali, ~/proj/atc deploy oldu.", "Selam Ali, ajan bitirdi.", ""):
            self.srv.text = bad
            self.assertIs(await self.picker.opening(self.pack, "x"), FALLBACK, bad)
            self.picker.misses = 0

    async def test_slow_is_a_fallback_within_its_deadline(self):
        self.srv.mode, self.picker.opening_deadline = "slow", 0.3
        self.assertIs(await self.picker.opening(self.pack, "x"), FALLBACK)
        self.assertEqual(self.logged[-1]["why"], "late")


class Holds(unittest.TestCase):
    def test_kind_follows_the_tool_and_the_second_sounds_like_a_second(self):
        pack, w = Pack("tr"), Wording(os.path.join(tempfile.mkdtemp(), "s.json"))
        p = Picker("http://x", None, lambda **kw: None, w, ("d", "c"))
        self.assertIn(p.hold(pack, "mcp__atc__wait", 0, lambda t: True), [t for t, _ in pack.PICK_HOLDS["session"]])
        self.assertIn(p.hold(pack, "mcp__atc__send", 0, lambda t: True), [t for t, _ in pack.PICK_HOLDS["any"]], "the session isn't writing yet")
        self.assertIn(p.hold(pack, "WebSearch", 0, lambda t: True), [t for t, _ in pack.PICK_HOLDS["web"]])
        self.assertIn(p.hold(pack, "Bash", 1, lambda t: True), [t for t, _ in pack.PICK_HOLDS["again"]])
        self.assertIs(p.hold(pack, "Bash", 0, lambda t: False), FALLBACK)


class Wordings(unittest.TestCase):
    def test_never_twice_running_and_habits_lead(self):
        path = os.path.join(tempfile.mkdtemp(), "s.json")
        w = Wording(path, random.Random(4))
        variants = [["a", 2], ["b", 1], ["c", 1], ["d", 1]]
        picks = [w.pick(variants) for _ in range(3000)]
        for i in range(len(picks) - 1):
            self.assertNotEqual(picks[i], picks[i + 1])
        self.assertGreater(picks.count("a"), 1.25 * sum(picks.count(k) for k in "bcd") / 3)
        self.assertEqual(Wording(path).said, picks[-60:], "kept across calls")

    def test_a_single_variant_still_plays(self):
        w = Wording(os.path.join(tempfile.mkdtemp(), "s.json"))
        self.assertEqual([w.pick([["x", 1]]) for _ in range(3)], ["x", "x", "x"])

    def test_every_bank_line_is_plain_speech(self):
        for code in ("tr", "en"):
            pack = Pack(code)
            for line in bank_lines(pack):
                self.assertNotIn("{", line, f"{code}: unfilled slot in {line!r}")
            self.assertEqual(set(pack.PICK_HOLDS), {"session", "web", "any", "again"})


if __name__ == "__main__":
    unittest.main()
