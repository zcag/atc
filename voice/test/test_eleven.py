#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp", "numpy", "soxr"]
# ///
"""ttsd's elevenlabs engine against a fake server, and speak()'s fallback to another engine when one fails or stays silent
before its first audio."""
import asyncio, json, os, sys, tempfile, threading, time, unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import numpy as np
from aiohttp.test_utils import make_mocked_request

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))
import eleven, ttsd

VOICE = "A" * 20

TONE = (np.sin(np.arange(24000) * 2 * np.pi * 440 / 24000) * 12000).astype("<i2").tobytes()


class Fake(BaseHTTPRequestHandler):
    asked, looked, status, delay = [], [], 200, 0

    def do_GET(self):
        Fake.looked.append(self.path)
        own = {"voice_id": VOICE, "name": "Mine", "labels": {"gender": "female"}, "description": None}
        shared = {"voice_id": "B" * 20, "name": "Theirs", "gender": "female", "cloned_by_count": 7, "description": "calm"}
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"voices": [shared if "shared" in self.path else own]}).encode())

    def log_message(self, *_):
        pass

    def do_POST(self):
        Fake.asked.append((self.path, self.headers.get("xi-api-key"), json.loads(self.rfile.read(int(self.headers["content-length"])))))
        time.sleep(Fake.delay)
        self.send_response(Fake.status)
        self.end_headers()
        self.wfile.write(TONE if Fake.status == 200 else b'{"detail": {"message": "no such voice"}}')


def stand_in(text, voice):
    yield np.full(240, .5, np.float32)
stand_in.rate = 24000


class Eleven(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        os.environ.update(TTS_ELEVEN_URL=f"http://127.0.0.1:{cls.server.server_port}", TTS_ELEVEN_KEY="k", TTS_ELEVEN_WAIT=".5",
                          TTS_ELEVEN_VOICES="podcast_m=ID1 en_x=ID2", TTS_ELEVEN_MODEL="eleven_flash_v2_5", TTS_FALLBACK="higgs")
        ttsd.LANGS[:] = ["tr", "en"]
        ttsd.STATE = eleven.STATE = tempfile.mkdtemp()
        eleven.FILE = f"{eleven.STATE}/eleven.json"

    def setUp(self):
        Fake.asked, Fake.looked, Fake.status, Fake.delay = [], [], 200, 0
        ttsd.DOWN.clear()
        ttsd.ENGINES = {"elevenlabs": ttsd.engine("elevenlabs", 1), "higgs": stand_in}

    def said(self):
        return [(e, len(b)) for e, b in ttsd.speak("elevenlabs", "podcast_m", "a line long enough for a second", 16000)]

    def test_asks_by_the_voices_id_with_the_key_and_language(self):
        pcm = b"".join(b for _, b in ttsd.speak("elevenlabs", "en_x", "a line long enough for a second", 16000))
        path, key, body = Fake.asked[0]
        self.assertEqual((path, key), ("/v1/text-to-speech/ID2/stream?output_format=pcm_24000", "k"))
        self.assertEqual(body, {"text": "a line long enough for a second", "model_id": "eleven_flash_v2_5", "language_code": "en"})
        self.assertAlmostEqual(len(pcm) / 2 / 16000, 1, delta=.05)
        self.assertEqual(ttsd.ENGINES["elevenlabs"].voices(), ["podcast_m", "en_x"])

    def test_a_refusal_falls_back_and_skips_it_for_a_while(self):
        Fake.status = 401
        self.assertEqual({e for e, _ in self.said()}, {"higgs"})
        Fake.status, n = 200, len(Fake.asked)
        self.assertEqual({e for e, _ in self.said()}, {"higgs"})
        self.assertEqual(len(Fake.asked), n, "asked again while down")
        self.assertGreater(ttsd.DOWN["elevenlabs"] - time.monotonic(), 600)

    def test_a_slow_first_byte_falls_back(self):
        Fake.delay = 1
        self.assertEqual({e for e, _ in self.said()}, {"higgs"})
        self.assertLess(ttsd.DOWN["elevenlabs"] - time.monotonic(), 200)

    def test_it_speaks_when_well(self):
        self.assertEqual({e for e, _ in self.said()}, {"elevenlabs"})

    def test_without_a_fallback_the_error_stands(self):
        del os.environ["TTS_FALLBACK"]
        try:
            Fake.status = 500
            with self.assertRaises(Exception):
                self.said()
        finally:
            os.environ["TTS_FALLBACK"] = "higgs"

    def test_lists_voices_per_language(self):
        ttsd.NAMES = ["elevenlabs"]
        os.environ["TALK_TTS_ENGINE"] = "elevenlabs"
        try:
            self.assertEqual(ttsd.lang_voices("tr")[-1:], ["podcast_m"])
            self.assertNotIn("podcast_m", ttsd.lang_voices("en"))
        finally:
            del os.environ["TALK_TTS_ENGINE"]

    def pick(self, **body):
        class Asked:
            async def json(self):
                return body
        ttsd.NAMES = ["elevenlabs"]
        return asyncio.run(ttsd.voice_pick(Asked()))

    def test_any_voice_id_is_tried_then_picked(self):
        got = self.pick(lang="tr", voice=VOICE, **{"with": {"model_id": "eleven_v4_turbo", "voice_settings": {"stability": .3}}})
        self.assertEqual(got.status, 200, got.text)
        now = json.loads(got.text)["tr"]
        self.assertEqual((now["current"], now["picked"]["name"], VOICE in now["voices"]), (VOICE, "Mine", True))
        self.assertEqual(ttsd.as_engine(VOICE, "higgs"), ("elevenlabs", VOICE))
        Fake.asked = []
        list(ttsd.speak("elevenlabs", VOICE, "hey", 24000, "tr"))
        self.assertEqual((Fake.asked[0][0].split("/")[3], Fake.asked[0][2]),
                         (VOICE, {"text": "hey", "model_id": "eleven_v4_turbo", "voice_settings": {"stability": .3}}))

    def test_a_voice_that_cannot_speak_is_not_picked(self):
        self.pick(lang="tr", voice="podcast_m")
        Fake.status = 404
        got = self.pick(lang="tr", voice="C" * 20)
        self.assertEqual((got.status, "no such voice (404)" in got.text), (502, True))
        self.assertEqual(ttsd.picks()["tr"], "podcast_m")

    def test_one_voice_speaks_each_language(self):
        for lang in ("tr", "en"):
            list(ttsd.speak("elevenlabs", "D" * 20, "hey", 24000, lang))
        self.assertEqual([a[2]["language_code"] for a in Fake.asked], ["tr", "en"])

    def test_a_voice_id_falls_back_to_the_language_s_usual_voice(self):
        heard = []

        def higgs(text, voice):
            heard.append(voice)
            yield np.full(240, .5, np.float32)
        higgs.rate, higgs.voices = 24000, lambda: ["usual_v", "podcast_m"]
        ttsd.ENGINES["higgs"], Fake.status, os.environ["TALK_TTS_VOICE"] = higgs, 500, "usual_v"
        try:
            for voice in (VOICE, VOICE, "podcast_m"):
                list(ttsd.speak("elevenlabs", voice, "hey", 24000, "tr"))
        finally:
            del os.environ["TALK_TTS_VOICE"]
        self.assertEqual(heard, ["usual_v", "usual_v", "podcast_m"])

    def test_find_lists_own_voices_then_the_library(self):
        rows = json.loads(asyncio.run(ttsd.voice_find(make_mocked_request("GET", "/api/voices/find?q=calm&gender=female&sort=cloned_by_count"))).text)
        self.assertEqual([(r["name"], r["own"], r.get("people")) for r in rows], [("Mine", True, None), ("Theirs", False, 7)])
        self.assertIn("/v1/shared-voices?search=calm&language=tr&sort=cloned_by_count&page_size=30&gender=female", Fake.looked)


if __name__ == "__main__":
    unittest.main()
