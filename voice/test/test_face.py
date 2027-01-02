#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp"]
# ///
"""The face's feed (face.py): every frame is announced early under the number it then plays as, a cut takes back what will
not play, and a face that asks for time holds only the start of a reply."""
import asyncio, json, os, struct, sys, unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from face import Face


def make(hold=0):
    f = Face("ws://none", None, lambda **kw: None)
    f.ws, f.hold, f.q, f.seen, f.cuts, f.played = True, hold, asyncio.Queue(), {}, [], {}
    return f


def drain(f):
    while not f.q.empty():
        m = f.q.get_nowait()
        if isinstance(m, str):
            cut = json.loads(m)["cut"]
            f.cuts.append(cut)
            f.seen = {k: v for k, v in f.seen.items() if k < cut}
        elif len(m) > 8:
            f.seen[struct.unpack_from("<II", m)[1]] = m[8:]


def tick(f, outbox, idle, quiet=False):
    """What Talk.speaker does around one frame. Returns whether the line is idle after it."""
    quiet = quiet or not outbox
    if not quiet and idle:
        quiet = f.waits(outbox)
    frame = None if quiet else outbox.pop(0)
    f.sent(outbox, frame is not None, frame is not None and bool(outbox))
    if frame:
        f.played[f.n] = frame[1]
    drain(f)
    return frame is None


def voice(n, tag=b"v"):
    return [(None, tag + bytes([i])) for i in range(n)]


class Feed(unittest.TestCase):
    def test_numbers_match_what_plays(self):
        for hold in (0, 30):
            f, out, idle = make(hold), [], True
            for i in range(300):
                if i in (20, 200):
                    out += voice(60, b"a" if i == 20 else b"b")
                idle = tick(f, out, idle)
            self.assertEqual(len(f.played), 120)
            self.assertEqual(f.seen, f.played)
            self.assertEqual(min(f.played), 20 + hold)

    def test_earlier_when_asked(self):
        f, out = make(), voice(200)
        f.ahead = 150
        tick(f, out, True)
        self.assertEqual(max(f.seen), 150)

    def test_known_early(self):
        f, out = make(), voice(60)
        tick(f, out, True)
        self.assertEqual(len(f.seen), 60)

    def test_interrupted(self):
        f, out, idle = make(), voice(60), True
        for _ in range(10):
            idle = tick(f, out, idle)
        out.clear()
        f.cut()
        for _ in range(5):
            idle = tick(f, out, idle)
        self.assertEqual(f.seen, f.played)
        out += voice(5, b"n")
        for _ in range(8):
            idle = tick(f, out, idle)
        self.assertEqual(f.seen, f.played)

    def test_paused_then_goes_on(self):
        f, out, idle = make(), voice(40), True
        for i in range(70):
            idle = tick(f, out, idle, quiet=10 <= i < 25)
        self.assertEqual(f.seen, f.played)
        self.assertEqual(len(f.played), 40)


if __name__ == "__main__":
    unittest.main()
