"""A clock that only waiting moves: a sleep takes exactly as long as it says and no real time, however slow the machine.
For tests whose waits are all timers; something real (a socket, a subprocess, a thread) would lose every race to it."""
import asyncio, time, unittest
from unittest import mock


class Clocked(unittest.IsolatedAsyncioTestCase):
    async def asyncSetUp(self):
        now, selector = time.monotonic(), asyncio.get_running_loop()._selector
        real = selector.select

        def select(timeout=None):
            nonlocal now
            ready = real(0 if timeout else timeout)
            if timeout and not ready:
                now += timeout
            return ready
        for p in (mock.patch.object(time, "monotonic", lambda: now), mock.patch.object(selector, "select", select)):
            p.start()
            self.addCleanup(p.stop)
