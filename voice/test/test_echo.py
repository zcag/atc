#!/usr/bin/env python3
"""--echo-order: an answer that repeats the question's verb after delta stopped is theirs, delta's own words coming
back while it talks are echo, and without the flag the old any-order rule stays."""
import os, sys, time, unittest
from types import SimpleNamespace as NS

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from test_press import talk
from langpack import Pack


def line(flag, began_after, said="Eski dosyalar arşivde duruyor. Orada kalsınlar mı?"):
    t = talk.Talk.__new__(talk.Talk)
    t.a, t.app, t.speaking, t.last_voice = NS(echo_order=flag), True, [], time.monotonic()
    t.said_recently = [(time.monotonic(), w) for w in said.lower().replace(".", "").replace("?", "").split()]
    t.began_after, t.began_at, t.in_speech, t.leaks, t.echoing, t.leaked_at, t.speaking = began_after, time.monotonic(), False, 0, False, None, []
    t.packs, t.lang, t.log = {"tr": Pack("tr")}, "tr", lambda **kw: None
    return t


class EchoOrder(unittest.TestCase):
    def test_an_answer_after_delta_stopped_is_theirs(self):
        self.assertFalse(line(True, 0.74).echo("kalsınlar."))
        anywhere = line(False, 0.74)
        anywhere.leaks = 2
        self.assertTrue(anywhere.echo("kalsınlar."))

    def test_delta_words_in_order_while_it_talks_are_echo(self):
        self.assertTrue(line(True, 0.0).echo("orada kalsınlar mı"))

    def test_their_own_words_over_delta_are_not(self):
        self.assertFalse(line(True, 0.0).echo("bekle turuncu olan dediğin hangisi"))

    def test_words_from_a_minute_ago_are_not_echo(self):
        t = line(True, 0.0)
        t.said_recently = [(time.monotonic() - 40 + i, w) for i, w in enumerate("wait for it to stop and wait".split())] + t.said_recently
        self.assertFalse(t.echo("wait, wait, stop"))


class Leaks(unittest.TestCase):
    def test_delta_own_words_twice_make_the_line_leak(self):
        t, now = line(True, 0.0), time.monotonic()
        for began, leaking in ((1, False), (1, False), (2, True)):
            t.began_at = now + began / 100
            self.assertTrue(t.overlapped("orada kalsınlar mı"))
            self.assertEqual(t.leaking(), leaking)
        self.assertTrue(t.echoed("kalsınlar"))

    def test_their_words_and_nods_do_not(self):
        t = line(True, 0.0)
        for heard in ("tamam", "evet evet", "peki fatura nerede", "tamam tamam"):
            t.overlapped(heard)
        self.assertFalse(t.leaking())

    def test_noise_does_not(self):
        t = line(True, 0.0)
        for began in range(4):
            t.began_at = began
            self.assertFalse(t.overlapped(""))
        self.assertFalse(t.leaking())

    def test_the_words_of_a_sentence_are_placed_by_its_length(self):
        t = line(True, 0.0)
        t.said_recently, t.shown, t.next_shown, t.steady, t.frames = [], None, None, 0, 1
        t.paused = t.pending = t.in_speech = False
        t.tools_open, t.reply, t.show = 0, None, lambda **_: None
        item = ["one two", 500, False, b""]
        t.follow(item)
        item[2] = True
        t.follow(item)
        (a, _), (b, _) = t.said_recently
        self.assertAlmostEqual(b - a, 10 * 4 / 7, 1)


class BargeAlone(unittest.TestCase):
    """The English transcriber writes a second late: voice pauses delta before any word is read, on a clean line."""
    def test_voice_alone(self):
        for leaks, heard, ms, theirs in ((0, "", 300, False), (0, "", 480, True), (0, "tamam", 480, False), (0, "tamam", 928, True),
                                         (2, "", 2000, False), (0, "fatura", 300, True)):
            t = line(True, 0.0)
            t.a.barge_alone, t.a.stop_words, t.leaks, t.barge_ms, t.stt = 450, True, leaks, ms, NS(partial=lambda _: heard)
            self.assertEqual(not t.own_voice(), theirs, (leaks, heard, ms))


if __name__ == "__main__":
    unittest.main()
