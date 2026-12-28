/** Speech into words while it is being said. Speech is cut into clips at pauses; the open clip is read again as it grows,
 * and audio is only let go once a reading covers it, so a failed request loses nothing. */

const RATE = 16000, FRAME = 320, FPS = RATE / FRAME;
const BAR = 3;
const FLOOR_S = 4;
const LEAD = 12;
const HANG = 12;
const MORE = 20;
const SETTLE = 35, LONG_ENOUGH = 8 * FPS, REST = 2 * FPS;
const TOO_LONG = 20 * FPS, CUT_WINDOW = 6 * FPS;
const SURE = 3 * FPS;
const RETRY_MS = [600, 1500, 3000];

export const wav = (frames) => {
  const n = frames.length * FRAME, b = new ArrayBuffer(44 + n * 2), v = new DataView(b), str = (at, s) => [...s].forEach((c, i) => v.setUint8(at + i, c.charCodeAt(0)));
  str(0, "RIFF"); v.setUint32(4, 36 + n * 2, true); str(8, "WAVEfmt "); v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
  v.setUint32(24, RATE, true); v.setUint32(28, RATE * 2, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true); str(36, "data"); v.setUint32(40, n * 2, true);
  frames.forEach((f, i) => new Int16Array(b, 44 + i * FRAME * 2, FRAME).set(f));
  return b;
};

export const join = (a, b) => (!a || !b || /\s$/.test(a) || /^[\s,.;:!?)]/.test(b) ? a + b : `${a} ${b}`);

/** read(wavBuffer, lang) resolves to {text, lang}; changed() runs whenever there is something new to draw. */
export class Dictate {
  constructor({ read, changed = () => {}, wait = (ms) => new Promise((r) => setTimeout(r, ms)) }) {
    Object.assign(this, { read, changed, wait });
    this.said = "";
    this.live = "";
    this.lang = "";
    this.trouble = "";
    this.bars = [];
    this.n = 0;
    this.covered = 0;
    this.heard = false;
    this.lastVoice = -Infinity;
    this.frames = [];
    this.start = 0;
    this.voiced = [];
    this.levels = [];
    this.recent = [];
    this.busy = null;
    this.ending = false;
    this.dead = false;
    this.sure = false;
  }

  get text() { return join(this.said, this.live); }
  get quiet() { return (this.n - Math.max(0, this.lastVoice)) / FPS; }
  get seconds() { return this.n / FPS; }

  push(frame) {
    if (this.dead || this.ending) return;
    let s = 0;
    for (const v of frame) s += v * v;
    const level = Math.sqrt(s / frame.length) / 32768;
    this.recent.push(level);
    if (this.recent.length > FLOOR_S * FPS) this.recent.shift();
    const voice = level > Math.max(.006, Math.min(.05, Math.min(...this.recent) * 3));
    if (voice) { this.lastVoice = this.n; this.heard = true; }
    this.frames.push(frame);
    this.levels.push(level);
    this.voiced.push(voice);
    const bar = Math.floor(this.n / BAR);
    this.bars[bar] = Math.max(this.bars[bar] || 0, level);
    this.n++;
    this.trim();
    this.step();
  }

  /** Silence before anyone speaks belongs to no clip. */
  trim() {
    if (this.busy || this.lastVoice >= this.start) return;
    const spare = this.frames.length - LEAD;
    if (spare > 0) this.drop(spare);
  }

  drop(k) {
    for (const q of [this.frames, this.levels, this.voiced]) q.splice(0, k);
    this.start += k;
    this.covered = Math.max(this.covered, this.start);
  }

  fresh() {
    let k = 0;
    for (let i = Math.max(0, this.covered - this.start); i < this.voiced.length; i++) if (this.voiced[i]) k++;
    return k;
  }

  step() {
    if (this.busy || this.dead) return;
    const fresh = this.fresh(), still = this.n - 1 - this.lastVoice;
    if (this.frames.length > TOO_LONG) return void this.ask(this.quietest(), true);
    if (fresh > 0 && (this.ending || fresh >= MORE || still >= HANG)) return void this.ask(this.n, false);
    if (!fresh && this.live && (this.ending || still >= REST || (still >= SETTLE && this.frames.length >= LONG_ENOUGH))) this.settle(this.n);
  }

  quietest() {
    const from = this.levels.length - CUT_WINDOW, W = 10;
    let best = this.levels.length, low = Infinity;
    for (let i = from; i + W <= this.levels.length; i++) {
      const s = this.levels.slice(i, i + W).reduce((a, b) => a + b, 0);
      if (s < low) { low = s; best = i + W / 2; }
    }
    return this.start + Math.floor(best);
  }

  settle(end) {
    this.said = join(this.said, this.live);
    this.live = "";
    this.sure = false;
    this.drop(end - this.start);
    this.changed();
  }

  ask(end, cut) {
    const clip = this.frames.slice(0, end - this.start);
    this.busy = this.attempt(clip).then((r) => {
      this.busy = null;
      if (this.dead) return;
      this.trouble = "";
      if (r.text || !this.live) this.live = r.text;
      if (r.text) { this.lang = r.lang; this.sure = clip.length >= SURE; }
      this.covered = end;
      if (cut) this.settle(end);
      this.changed();
      this.step();
    }, (e) => {
      this.busy = null;
      if (this.dead) return;
      this.trouble = e.message || String(e);
      this.changed();
    });
  }

  async attempt(clip) {
    const body = wav(clip);
    for (let i = 0; ; i++) {
      try { return await this.read(body, this.sure ? this.lang : ""); } catch (e) {
        if (this.dead || i >= RETRY_MS.length || (e.status >= 400 && e.status < 500)) throw e;
        this.trouble = e.message || String(e);
        this.changed();
        await this.wait(RETRY_MS[i]);
      }
    }
  }

  /** No more audio is coming: resolves to true once every word is in, false when the last of it could not be read. */
  async finish() {
    this.ending = true;
    this.trouble = "";
    this.step();
    while (this.busy) await this.busy;
    if (!this.dead && !this.trouble && this.live) this.settle(this.n);
    return !this.trouble;
  }

  cancel() { this.dead = true; }
}
