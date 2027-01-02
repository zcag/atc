"""The call's face (TALK_FACE): a service that draws whoever is on the line from the voice. It gets every frame that
goes out, with the voice still queued up to 2 s early, so the picture can be ready when the sound plays. Frames are
numbered from the start of the call; the line tells the screen which one it plays ("at"). What the service sends back is
{"hold_ms": N, "ahead_ms": M}: how much voice it must know before the first sound of a reply, and how early it wants the rest. Losing it never touches the voice."""
import asyncio, json, struct

import aiohttp

AHEAD = 100
AHEAD_MAX = 250
HOLD_MAX = 50


class Face:
    def __init__(self, url, http, log):
        self.url, self.http, self.log = url, http, log
        self.q, self.ws, self.task = asyncio.Queue(), None, None
        self.n, self.fed, self.start, self.hold, self.ahead, self.told = -1, 0, None, 0, AHEAD, {}

    def open(self):
        self.task = self.task or asyncio.create_task(self.run())

    def close(self):
        if self.task:
            self.task.cancel()

    async def run(self):
        while True:
            try:
                async with self.http.ws_connect(self.url, heartbeat=10) as ws:
                    self.q, self.ws, self.fed = asyncio.Queue(), ws, 0
                    self.put(json.dumps(self.told))
                    pump = asyncio.create_task(self.pump(ws))
                    try:
                        async for m in ws:
                            if m.type == aiohttp.WSMsgType.TEXT:
                                wants = json.loads(m.data)
                                self.hold = min(HOLD_MAX, int(wants.get("hold_ms", 0)) // 20)
                                self.ahead = min(AHEAD_MAX, int(wants.get("ahead_ms", AHEAD * 20)) // 20)
                    finally:
                        pump.cancel()
            except (aiohttp.ClientError, OSError, ValueError) as e:
                self.log(event="face-lost", error=repr(e))
            self.ws, self.hold, self.ahead, self.start = None, 0, AHEAD, None
            await asyncio.sleep(3)

    async def pump(self, ws):
        try:
            while True:
                m = await self.q.get()
                await (ws.send_bytes(m) if isinstance(m, bytes) else ws.send_str(m))
        except (ConnectionError, RuntimeError):
            await ws.close()

    def put(self, m):
        if self.ws and self.q.qsize() < 500:
            self.q.put_nowait(m)

    def tell(self, **kw):
        new = {k: v for k, v in kw.items() if self.told.get(k) != v}
        self.told.update(new)
        if new:
            self.put(json.dumps(new))

    def waits(self, outbox):
        """A reply is ready to start from silence: true while the face needs to hear more of it first."""
        if self.start is None:
            self.start = self.n + 1 + self.hold
        self.feed(outbox, self.start)
        return self.n + 1 < self.start

    def sent(self, outbox, voice, more):
        """One frame went out: voice when it came from outbox, more when the next one will too."""
        self.n += 1
        self.put(struct.pack("<II", self.n, self.n))
        if voice:
            self.start, self.fed = None, max(0, self.fed - 1)
        elif self.fed and self.start is None:
            self.cut(self.n)
        if more:
            self.feed(outbox, self.n + 1)

    def feed(self, outbox, first):
        for i in range(self.fed, min(len(outbox), self.ahead)):
            self.put(struct.pack("<II", max(self.n, 0), first + i) + outbox[i][1])
            self.fed = i + 1

    def cut(self, at=None):
        """What was sent early, from frame `at` on, will not play after all."""
        self.fed, self.start = 0, None
        self.put(json.dumps({"cut": self.n + 1 if at is None else at}))
