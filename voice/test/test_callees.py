#!/usr/bin/env -S uv run --script
# /// script
# dependencies = ["aiohttp"]
# ///
"""Someone `atc dial` called is answered like a guest while their call is open, the line dials them, and the guests'
conversation gets the call's brief once, in front of the first turn of each call with them."""
import asyncio, os, sys, tempfile, unittest
from types import SimpleNamespace as NS

import aiohttp  # noqa: F401  the real one, before test_press stubs what talk needs
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
os.environ.update(DELTA_CALL_BRIDGE="0", TALK_STATE=tempfile.mkdtemp())
from test_press import talk
from langpack import Pack
import call


class Callees(unittest.TestCase):
    def setUp(self):
        d = tempfile.mkdtemp()
        talk.GUESTS = call.GUESTS = os.path.join(d, "guests")
        talk.CALLEES = call.CALLEES = os.path.join(d, "callees")
        talk.GUESTS_HOME = os.path.join(d, "home")
        with open(talk.GUESTS, "w") as f:
            f.write("pat 12025550121\n")
        with open(talk.CALLEES, "w") as f:
            f.write("# callees\nada 12025550199 Ada L\n")

    def test_answered_and_dialed_while_open(self):
        self.assertEqual(talk.guest_of("+1 202 555 0199"), "ada")
        self.assertEqual(talk.guest_called("ada"), "Ada L")
        self.assertEqual(talk.guest_of("+1 202 555 0121"), "pat")
        self.assertTrue(call.guest_number("ada", "12025550199"))
        self.assertFalse(call.guest_number("ada", "12025550121"))
        os.remove(talk.CALLEES)
        self.assertIsNone(talk.guest_of("+1 202 555 0199"))
        self.assertFalse(call.guest_number("ada", "12025550199"))

    def test_brief_goes_once_in_front_of_the_first_turn(self):
        pack = Pack("en", "delta", "Ada")
        self.assertIsNone(talk.call_brief(pack, "ada"))
        os.makedirs(os.path.join(talk.GUESTS_HOME, "ada"))
        with open(os.path.join(talk.GUESTS_HOME, "ada", "call.md"), "w") as f:
            f.write("# Call to ada\nReason: confirm Friday\n")
        brief = talk.call_brief(pack, "ada")
        self.assertIn("confirm Friday", brief)
        self.assertIn("call.md", brief)

        sent = []
        b = talk.HubBrain(NS(hub="http://x"), None)

        class WS:
            closed = False

            async def send_str(self, s):
                sent.append(s)
                b.events.put_nowait({"type": "done"})

        b.guest, b.brief, b.ws = "ada", brief, WS()

        async def nothing():
            pass

        b.start, b.quiet = nothing, nothing

        async def turns():
            for text in ("hello", "again"):
                async for _ in b.turn(text):
                    pass

        asyncio.run(asyncio.wait_for(turns(), 2))
        self.assertIn("confirm Friday", sent[0])
        self.assertIn("[guest ada on the phone] hello", sent[0])
        self.assertNotIn("confirm Friday", sent[1])


if __name__ == "__main__":
    unittest.main()
