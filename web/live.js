// A live character ("kind": "live"): video of a person, drawn by the face service while they speak and decoded here. Every
// picture carries the moment of the call's sound it belongs to, and waits for the speaker to get there. Where the pictures
// and the speaker's place come from is the source's business: this page's own socket, or the phone app's bridge.

const SOON = 20, FAR = 3000, KEEP = 150, RETRY = 1500;

/** What to do with the pictures in hand when the speaker is at `at` ms (-1: no sound): how many to decode now. One far from
 *  the sound belongs to another clock (the face idling before the call's sound started), so it doesn't wait. */
export function due(waiting, at) {
  let n = 0;
  while (n < waiting.length && (at < 0 || waiting[n].ms <= at + SOON || waiting[n].ms - at > FAR)) n++;
  return n;
}

/** Where a portrait of side 1 sits in a w x h view: [x, y, side]. A tall view shows it a bit wider than the screen. */
export function place(w, h, { zoom = 1.3, top = .34 } = {}) {
  const side = Math.min(w * zoom, h);
  return [(w - side) / 2, (h - side) * top, side];
}

/** One message of the service: [u32 ms][u8 whole][VP8]. */
export const packet = (buf) => ({ ms: new DataView(buf.buffer, buf.byteOffset).getUint32(0, true), whole: buf[4] === 1, data: buf.subarray(5) });

/** This page's own connection to the service, for browser calls and the editor's preview. */
export function socketSource(name, playing) {
  const got = [];
  let ws, gone = false;
  const open = () => {
    ws = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/call/face?character=${encodeURIComponent(name)}`);
    ws.binaryType = "arraybuffer";
    ws.onmessage = (e) => { if (typeof e.data !== "string") got.push(new Uint8Array(e.data)); };
    ws.onclose = () => { if (!gone) setTimeout(() => !gone && open(), RETRY); };
  };
  open();
  return { take: () => got.splice(0), playing, close() { gone = true; ws.close(); } };
}

export function live(canvas, spec, source, opts = {}) {
  if (!window.VideoDecoder) throw new Error("no video decoder here");
  const pen = canvas.getContext("2d"), square = document.createElement("canvas"), ink = square.getContext("2d"), glow = document.createElement("canvas");
  glow.width = glow.height = 48;
  const dim = glow.getContext("2d");
  let waiting = [], picture = null, fresh = false, decoder = null, raf, drew = false;
  const begin = () => {
    decoder = new VideoDecoder({
      output: (f) => { picture?.close(); picture = f; fresh = true; },
      error: (e) => { console.warn("live face:", e.message); decoder = null; },
    });
    decoder.configure({ codec: "vp8", optimizeForLatency: true });
  };
  const draw = () => {
    const k = Math.min(devicePixelRatio || 1, 2), W = Math.round(canvas.clientWidth * k), H = Math.round(canvas.clientHeight * k);
    if (!W || !H || !fresh && canvas.width === W && canvas.height === H) return;
    fresh = false;
    if (canvas.width !== W || canvas.height !== H) { canvas.width = W; canvas.height = H; }
    const [x, y, side] = place(W, H, spec.view), s = Math.round(side);
    if (square.width !== s) square.width = square.height = s;
    ink.globalCompositeOperation = "copy";
    ink.drawImage(picture, 0, 0, s, s);
    ink.globalCompositeOperation = "destination-in";
    const soft = (x1, y1, a, b) => {
      const g = ink.createLinearGradient(0, 0, x1, y1);
      g.addColorStop(0, `rgba(0,0,0,${a ? 0 : 1})`); g.addColorStop(a, "#000"); g.addColorStop(1 - b, "#000"); g.addColorStop(1, `rgba(0,0,0,${b ? 0 : 1})`);
      ink.fillStyle = g; ink.fillRect(0, 0, s, s);
    };
    if (s < H - 1) soft(0, s, .14, .16);
    if (s < W - 1) soft(s, 0, .12, .12);
    dim.filter = "blur(9px)";
    dim.drawImage(picture, -16, -16, 80, 80);
    pen.drawImage(glow, 0, 0, W, H);
    pen.fillStyle = "rgba(8,9,12,.45)";
    pen.fillRect(0, 0, W, H);
    pen.drawImage(square, x, y);
    if (!drew) { drew = true; opts.first?.(); }
  };
  const tick = () => {
    raf = requestAnimationFrame(tick);
    for (const b of source.take()) waiting.push(packet(b));
    if (waiting.length > KEEP) waiting = waiting.slice(Math.max(0, waiting.findLastIndex((p) => p.whole)));
    for (const p of waiting.splice(0, due(waiting, source.playing()))) {
      if (!decoder) { if (!p.whole) continue; begin(); }
      decoder.decode(new EncodedVideoChunk({ type: p.whole ? "key" : "delta", timestamp: p.ms * 1000, data: p.data }));
    }
    if (picture) draw();
  };
  raf = requestAnimationFrame(tick);
  return () => { cancelAnimationFrame(raf); source.close(); picture?.close(); if (decoder?.state !== "closed") decoder?.close(); };
}
