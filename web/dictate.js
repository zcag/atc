/** Speech into words while it is being said. Speech is cut into clips at pauses; the open clip is read again as it grows,
 * and audio is only let go once a reading covers it, so a failed request loses nothing. */

const RATE = 16000, FRAME = 320, FPS = RATE / FRAME;
const BAR = 3;
const FLOOR_S = 4;
const LEAD = 12;
const HANG = 12;
const MORE = 10;
const SETTLE = 35, LONG_ENOUGH = 8 * FPS, REST = 2 * FPS;
const TOO_LONG = 20 * FPS, CUT_WINDOW = 6 * FPS;
const NEAR = FPS / 2;
const PITCHED = .7, STEADY = 4;
const RETRY_MS = [600, 1500, 3000];

export const wav = (frames) => {
  const n = frames.length * FRAME, b = new ArrayBuffer(44 + n * 2), v = new DataView(b), str = (at, s) => [...s].forEach((c, i) => v.setUint8(at + i, c.charCodeAt(0)));
  str(0, "RIFF"); v.setUint32(4, 36 + n * 2, true); str(8, "WAVEfmt "); v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
  v.setUint32(24, RATE, true); v.setUint32(28, RATE * 2, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true); str(36, "data"); v.setUint32(40, n * 2, true);
  frames.forEach((f, i) => new Int16Array(b, 44 + i * FRAME * 2, FRAME).set(f));
  return b;
};

export const join = (a, b) => (!a || !b || /\s$/.test(a) || /^[\s,.;:!?)]/.test(b) ? a + b : `${a} ${b}`);

const SCRATCH = /^(scratch that|delete that|bunu sil|sil bunu)[.!,]*$/i;
/** "Send it" ends the text as a phrase of its own: after a stop or a comma, or said twice. */
const SEND = /(?:^|[.!?…,]\s+)(?:ok(?:ay)?,?\s+)?(?:send it|gönder)[.!,…]*$|\s(?:send it|gönder)(?:[.!,…]*\s+(?:send it|gönder))+[.!,…]*$/i;
const AGAIN = /(?:^|\s+)(?:ok(?:ay)?,?\s+)?(?:send it|gönder)[.!,…]*$/i;
const sentences = (t) => t.match(/\S[^]*?(?:[.!?…]+(?=\s|$)|$)\s*/g) || [];

/** "Scratch that", said as a sentence of its own, takes back the sentence before it. */
export const scratch = (t) => {
  if (!sentences(t).some((s) => SCRATCH.test(s.trim()))) return t;
  const out = [];
  for (const s of sentences(t)) SCRATCH.test(s.trim()) ? out.pop() : out.push(s);
  return out.join("").trimEnd();
};

/** The text without its closing "send it", or null when it doesn't end in one. */
export const unsend = (t) => {
  if (!SEND.test(t)) return null;
  while (AGAIN.test(t)) t = t.replace(AGAIN, "");
  return t.replace(/,$/, ".").trimEnd();
};

/** Whether two frames in a row hold a voice's pitch, 80 to 400 Hz. Taps, scrolling and rustling have none. */
export const pitched = (a, b) => {
  const x = [];
  for (const f of [a, b]) for (let i = 0; i + 4 <= f.length; i += 4) x.push((f[i] + f[i + 1] + f[i + 2] + f[i + 3]) / 4);
  const mean = x.reduce((p, v) => p + v, 0) / x.length;
  for (let i = 0; i < x.length; i++) x[i] -= mean;
  for (let lag = 10; lag <= 50; lag++) {
    let xy = 0, xx = 0, yy = 0;
    for (let i = lag; i < x.length; i++) { xy += x[i] * x[i - lag]; xx += x[i] * x[i]; yy += x[i - lag] * x[i - lag]; }
    if (xx && yy && xy / Math.sqrt(xx * yy) > PITCHED) return true;
  }
  return false;
};

/** What was pointed at while talking: a few words stay in the sentence, more go on lines of their own. */
export const quoted = (t) => (t.length <= 60 && !t.includes("\n") ? `"${t}"` : `\n\n${t.split("\n").map((l) => `> ${l}`.trimEnd()).join("\n")}\n\n`);

/** read(wavBuffer) resolves to {text}; changed() runs whenever there is something new to draw. */
export class Dictate {
  constructor({ read, changed = () => {}, wait = (ms) => new Promise((r) => setTimeout(r, ms)) }) {
    Object.assign(this, { read, changed, wait });
    this.said = "";
    this.live = "";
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
    this.marks = [];
    this.over = false;
    this.prev = null;
    this.tone = 0;
    this.lastTone = -Infinity;
  }

  get text() { return scratch(this.marks.reduce((t, m) => join(t, m.text), join(this.said, this.live))); }
  get quiet() { return (this.n - Math.max(0, this.lastVoice)) / FPS; }
  get seconds() { return this.n / FPS; }

  push(frame) {
    if (this.dead || this.ending) return;
    let s = 0;
    for (const v of frame) s += v * v;
    const level = Math.sqrt(s / frame.length) / 32768;
    this.recent.push(level);
    if (this.recent.length > FLOOR_S * FPS) this.recent.shift();
    const loud = level > Math.max(.006, Math.min(.05, Math.min(...this.recent) * 3));
    this.tone = loud && this.prev && pitched(this.prev, frame) ? this.tone + 1 : 0;
    this.prev = frame;
    /** Speech starts with a steady pitch; after that its unpitched sounds count too, while they stay close to it. */
    if (this.tone >= STEADY) this.lastTone = this.n;
    const voice = loud && this.n - this.lastTone <= HANG;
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

  /** Puts text between what was said before now and what comes after, at the gap between words nearest to now. */
  mark(text) {
    this.marks.push({ at: this.n, text });
    this.changed();
    this.step();
  }

  place() {
    const { text } = this.marks.shift();
    this.said = join(this.said, text);
    this.changed();
    this.step();
  }

  fresh() {
    let k = 0;
    for (let i = Math.max(0, this.covered - this.start); i < this.voiced.length; i++) if (this.voiced[i]) k++;
    return k;
  }

  step() {
    if (this.busy || this.dead) return;
    const fresh = this.fresh(), still = this.n - 1 - this.lastVoice, mark = this.marks[0];
    if (mark) {
      if (mark.end == null) {
        const talking = this.voiced.slice(-HANG).some(Boolean), at = mark.at - this.start;
        if (!this.ending && talking && this.n < mark.at + NEAR) return;
        mark.end = talking ? this.quietest(at - NEAR, at + NEAR, 4) : mark.at;
      }
      const end = Math.max(this.start, mark.end);
      const spoke = (from, to) => this.voiced.slice(Math.max(0, from - this.start), Math.max(0, to - this.start)).some(Boolean);
      if (spoke(this.start, end) && spoke(Math.min(this.covered, end), Math.max(this.covered, end))) return void this.ask(end, true);
      if (!spoke(this.start, end)) { this.live = ""; this.covered = this.start; } else this.settle(end);
      return this.place();
    }
    if (this.frames.length > TOO_LONG) return void this.ask(this.quietest(this.levels.length - CUT_WINDOW, this.levels.length, 10), true);
    if (fresh > 0 && (this.ending || fresh >= MORE || still >= HANG)) return void this.ask(this.n, false);
    if (!fresh && this.live && (this.ending || still >= REST || (still >= SETTLE && this.frames.length >= LONG_ENOUGH))) this.settle(this.n);
    if (!fresh && !this.live && !this.ending && !this.over && still >= REST) this.command();
  }

  quietest(from, to, W) {
    to = Math.min(to, this.levels.length);
    let best = to, low = Infinity;
    for (let i = Math.max(0, from); i + W <= to; i++) {
      const s = this.levels.slice(i, i + W).reduce((a, b) => a + b, 0);
      if (s < low) { low = s; best = i + W / 2; }
    }
    return this.start + Math.floor(best);
  }

  command() {
    const text = unsend(this.said);
    if (text == null) return;
    this.said = text;
    this.over = true;
    this.changed();
  }

  settle(end) {
    this.said = scratch(join(this.said, this.live));
    this.live = "";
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
      try { return await this.read(body); } catch (e) {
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
