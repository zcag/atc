import { html, useState, useEffect, useLayoutEffect, useRef } from "./vendor/preact-htm.js";
import { Call } from "./call.js";
import { Dictate, join, quoted } from "./dictate.js";
import { ICON_PATHS } from "./tile.js";
import { tip } from "./keys.js";

const HOLD_MS = 500;
const LANG = "atc.dictLang";
const IDLE_S = 60;
const SILENT_S = 4;
const STEP = 5, THICK = 3, PER_BAR = 3;
const TOUCH = matchMedia("(pointer: coarse)").matches;
const icon = (k) => html`<svg class="i" viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" dangerouslySetInnerHTML=${{ __html: ICON_PATHS[k] }}></svg>`;

let READY = false;
let TIDY = false;
export const dictationReady = (on, tidy) => { READY = on; TIDY = tidy; };
/** The dictation going on, for a selection made while talking to point at. */
export const dictating = () => (ON?.phase === "on" ? ON : null);

const TIPS = ["", "Select something in the conversation to point at it", "Say \u201cscratch that\u201d to take back a sentence", "Say \u201csend it\u201d and pause to send"];
const TIPPED = "atc.dictTips", TIP_TIMES = 12;

const BOXES = [];
let ON = null, pressedAt = 0;

async function read(body, lang, words) {
  const res = await fetch(`/api/dictate${lang ? `?lang=${lang}` : ""}`, { method: "POST", headers: { "Content-Type": "audio/wav", ...(words && { "X-Words": encodeURIComponent(words) }) }, body });
  if (!res.ok) throw Object.assign(new Error((await res.text()).trim() || res.statusText), { status: res.status });
  return res.json();
}

async function openMic(onFrame) {
  const stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } });
  const track = stream.getAudioTracks()[0], ctx = new AudioContext({ latencyHint: "interactive" });
  const close = () => { stream.getTracks().forEach((t) => t.stop()); ctx.close().catch(() => {}); };
  try {
    ctx.resume();
    await ctx.audioWorklet.addModule("call-worklet.js");
    const up = new AudioWorkletNode(ctx, "call-up", { numberOfInputs: 1, numberOfOutputs: 1, channelCount: 1, channelCountMode: "explicit" });
    up.port.onmessage = (e) => onFrame(new Int16Array(e.data));
    ctx.createMediaStreamSource(stream).connect(new BiquadFilterNode(ctx, { type: "lowpass", frequency: 7000 })).connect(up).connect(ctx.destination);
  } catch (e) { close(); throw e; }
  return { close, track };
}

const WHY = { NotAllowedError: "The microphone is blocked for atc. Allow it in the browser's or phone's settings.", NotFoundError: "No microphone found.", NotReadableError: "Another app is using the microphone." };

/** One prompt box's dictation. Words go into the box's own text at the cursor as they settle, so a reload keeps them. */
class Box {
  constructor(tick) { this.tick = tick; this.phase = null; this.now = {}; }

  async start() {
    if (this.phase) return;
    if (!READY) return void (location.hash = "#/settings#stt");
    if (!navigator.mediaDevices?.getUserMedia || !window.AudioWorkletNode) return void (location.hash = "#/settings#reach");
    if (Call.live()) return this.now.say?.("The call is using the microphone.");
    ON?.done();
    ON = this;
    const { value, area } = this.now, ta = area.current, inIt = ta && document.activeElement === ta;
    this.was = value;
    this.before = inIt ? value.slice(0, ta.selectionStart) : value;
    this.after = inIt ? value.slice(ta.selectionEnd) : "";
    this.settled = "";
    this.then = null;
    this.mic = null;
    this.last = null;
    const words = [...new Set(this.now.words?.() || [])].join(", ").slice(0, 400), told = +localStorage.getItem(TIPPED) || 0;
    this.hint = told < TIP_TIMES ? TIPS[told % TIPS.length] : "";
    localStorage.setItem(TIPPED, told + 1);
    const d = this.d = new Dictate({ read: (body, l) => read(body, l, words), lang: localStorage.getItem(LANG) || "", changed: () => this.changed(d) });
    this.to("opening");
    try {
      const mic = await openMic((f) => this.frame(d, f));
      if (this.d !== d || this.phase !== "opening") return mic.close();
      this.mic = mic;
      mic.track.onended = () => this.d === d && this.done();
      navigator.wakeLock?.request("screen").then((l) => (this.d === d && this.mic ? (this.lock = l) : l.release()), () => {});
    } catch (e) {
      if (this.d !== d) return;
      this.end();
      this.now.say?.(WHY[e.name] || `Couldn't open the microphone: ${e.message}`);
    }
  }

  frame(d, f) {
    if (this.d !== d || !["opening", "on"].includes(this.phase)) return;
    if (this.phase === "opening") {
      if (!this.mic) return;
      if (TOUCH) navigator.vibrate?.(10);
      this.to("on");
    }
    d.push(f);
    const silent = !d.heard && d.seconds > SILENT_S;
    if (silent !== this.silent) { this.silent = silent; this.tick(); }
    if (d.quiet > IDLE_S) this.done();
  }

  changed(d) {
    if (this.d !== d) return;
    if (d.said !== this.settled) { this.settled = d.said; this.now.set(join(join(this.before, d.said), this.after)); }
    if (d.over && this.phase === "on") return void this.done("send");
    this.tick();
  }

  point(text) { this.d.mark(quoted(text)); this.root.current?.focus({ preventScroll: true }); }

  async tidy() {
    const { said, now, tidied } = this.last, put = (text, t) => { this.now.set(text); this.last = { said, now: text, tidied: t }; };
    if (tidied) return void put(said, false);
    this.busy(true);
    try {
      const res = await fetch("/api/dictate/tidy", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ text: said }) });
      if (!res.ok) throw new Error((await res.text()).trim() || res.statusText);
      const { text } = await res.json();
      if (this.last && this.now.value === now) put(text, true);
    } catch (e) { this.now.say?.(`Couldn't tidy it: ${e.message}`); }
    this.busy(false);
  }

  busy(on) { this.tidying = on; this.tick(); }

  to(phase) { this.phase = phase; this.tick(); }

  closeMic() {
    this.mic?.close();
    this.lock?.release().catch(() => {});
    this.mic = this.lock = null;
  }

  end() {
    this.closeMic();
    if (this.d?.said) localStorage.setItem(LANG, this.d.lang);
    this.d?.cancel();
    this.d = null;
    this.silent = false;
    if (ON === this) ON = null;
    this.to(null);
  }

  /** The microphone closes at once; the box opens again when the last words are in. */
  async done(then = "edit") {
    if (!this.phase || this.phase === "ending") return void (this.phase && then === "send" && (this.then = then));
    const d = this.d;
    this.then = then;
    this.closeMic();
    this.to("ending");
    const all = await d.finish();
    if (this.d !== d) return;
    if (!all) return this.to("stuck");
    this.finished();
  }

  finished() {
    const send = this.then === "send", at = join(this.before, this.settled).length, had = !!this.settled;
    const now = join(join(this.before, this.settled), this.after);
    this.last = had && !send ? { said: now, now, tidied: false } : null;
    this.end();
    setTimeout(() => {
      if (!this.now.on) return;
      if (send) this.now.send();
      const ta = this.now.area.current;
      if (!ta || (send && TOUCH) || (TOUCH && had)) return;
      ta.focus({ preventScroll: true });
      if (!send) ta.setSelectionRange(at, at);
    });
  }

  drop() {
    const words = join(join(this.before, this.d.text), this.after), set = this.now.set;
    if (this.d.text) this.now.say?.("Discarded what you said.", { undo: () => set(words) });
    set(this.was);
    this.settled = "";
    this.then = "edit";
    this.before = this.was;
    this.finished();
  }
}

/** value and set are the box's text, area its textarea's ref, send what Enter does, words() names likely to be said. */
export function useDictation({ value, set, area, send, say, words }) {
  const [, tick] = useState(0);
  const root = useRef();
  const box = useRef();
  if (!box.current) box.current = new Box(() => tick((n) => n + 1));
  const b = box.current;
  Object.assign(b.now, { value, set, area, send, say, words });
  b.root = root;
  useEffect(() => {
    b.now.on = true;
    BOXES.push(b);
    return () => { b.now.on = false; BOXES.splice(BOXES.indexOf(b), 1); b.done(); };
  }, []);
  return b;
}

/** By the events' own times: opening the microphone can hold the page up long enough to make a tap look held. */
const letGo = (e) => { if (pressedAt && e.timeStamp - pressedAt > HOLD_MS) ON?.done(); pressedAt = 0; };

addEventListener("pointerup", letGo, true);
addEventListener("pointercancel", () => { pressedAt = 0; }, true);
addEventListener("keyup", (e) => { if (e.code === "KeyV" || e.key === "Alt") letGo(e); }, true);
addEventListener("blur", () => { pressedAt = 0; });
addEventListener("keydown", (e) => {
  const swallow = () => { e.preventDefault(); e.stopImmediatePropagation(); };
  if (e.code === "KeyV" && e.altKey && !e.ctrlKey && !e.metaKey && !e.shiftKey && !e.target.closest?.(".xterm")) {
    const front = BOXES.findLast((b) => (b.root.current || b.now.area.current)?.offsetParent);
    if (!front && !ON) return;
    swallow();
    if (e.repeat) return;
    if (ON) return void ON.done();
    pressedAt = e.timeStamp;
    return void front.start();
  }
  if (!ON || !(e.target === document.body || ON.root.current?.contains(e.target)) || e.metaKey || e.ctrlKey || e.altKey) return;
  if (e.key === "Escape") { swallow(); ON.done(); }
  else if (e.target.closest?.("button") && (e.key === "Enter" || e.key === " ")) return;
  else if (e.key === "Enter" && !e.shiftKey) { swallow(); ON.done("send"); }
  else if (e.key.length === 1 || e.key === "Backspace") { swallow(); ON.done(); }
}, true);

export function DictButton({ d, cls = "btn quiet icon" }) {
  const press = (e) => {
    if (e.button) return;
    e.preventDefault();
    pressedAt = e.timeStamp;
    d.start();
  };
  return html`<button type="button" class="${cls} micb ${READY ? "" : "unset"}" aria-label="Dictate" aria-keyshortcuts="Alt+V" title=${READY ? tip("dictate", "Dictate: tap to start and again to stop, or hold to talk") : "Dictate: needs speech to text, set it up"}
    onPointerDown=${READY ? press : null} onClick=${(e) => (!READY || e.detail === 0) && d.start()} onContextMenu=${(e) => e.preventDefault()}>${icon("mic")}</button>`;
}

/** Offered under a dictated text until it is edited: the prompt it was meant to be, and back to what was said. */
export function DictTidy({ d }) {
  if (!TIDY || d.phase || !d.last || d.now.value !== d.last.now || d.last.said.split(/\s+/).length < 8) return null;
  return html`<div class="chips dtidy"><button type="button" class="chip" disabled=${d.tidying} aria-busy=${!!d.tidying} onClick=${() => d.tidy()}
    title=${d.last.tidied ? "Put back your exact words" : "Take out the ums, false starts and repeats"}>${icon(d.last.tidied ? "back" : "wand")}${d.last.tidied ? "As I said it" : d.tidying ? "Tidying" : "Tidy"}</button></div>`;
}

const words = (t) => t.match(/\S+\s*/g) || [];

/** Stands where the textarea was: the text around the cursor, and the words arriving at it. */
export function DictText({ d, cls = "" }) {
  const el = useRef(), caret = useRef();
  const { said, live } = d.d || { said: "", live: "" };
  const kept = words(said), all = words(d.d?.text || ""), lead = join(d.before || "", all.length ? "\0" : "").replace("\0", "");
  useLayoutEffect(() => { d.root.current = el.current.closest(".dicting") || el.current; el.current.focus({ preventScroll: true }); return () => { d.root.current = null; }; }, []);
  useLayoutEffect(() => {
    const box = el.current, c = caret.current;
    const low = c.offsetTop + c.offsetHeight + 6 - box.clientHeight;
    if (box.scrollTop < low) box.scrollTop = low;
  }, [said, live]);
  const hint = all.length ? "" : d.phase === "opening" ? "Opening the microphone" : d.silent ? `Nothing heard yet${d.mic?.track.label ? ` from ${d.mic.track.label}` : ""}` : d.phase === "on" ? (d.hint && (d.root.current?.closest(".tx-wrap") || !d.hint.startsWith("Select")) ? `Listening. ${d.hint}` : "Listening") : "";
  return html`<div class="dtx ${cls} ${d.phase}" ref=${el} tabindex="-1" aria-label="Dictation" onClick=${() => d.done()}>
    ${lead}${all.map((w, i) => html`<span key=${`${i}:${w.trim()}`} class="dw ${i < kept.length ? "" : "live"}">${w}</span>`)}<i class="dcar" ref=${caret} aria-hidden="true"></i>${hint && html`<span class="dhint" role="status">${hint}</span>`}${d.after && html`<span class="daft">${d.after}</span>`}
    <span class="sr" aria-live="polite">${said}</span>
  </div>`;
}

const clock = (s) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, "0")}`;

/** The voice as it comes in. A stretch is drawn in the live colour until its words are in the box, then in ink. */
function Wave({ d }) {
  const cv = useRef(), tm = useRef();
  useEffect(() => {
    const c = cv.current, g = c.getContext("2d"), box = d.root.current;
    let raf = 0, at = 0, readTo = 0, glow = 0, ink, live, faint, colours = 0;
    const draw = () => {
      raf = requestAnimationFrame(draw);
      const e = d.d;
      if (!e) return;
      const w = c.clientWidth, h = c.clientHeight, k = devicePixelRatio || 1;
      if (c.width !== Math.round(w * k) || c.height !== Math.round(h * k)) { c.width = Math.round(w * k); c.height = Math.round(h * k); }
      if (Date.now() - colours > 1000) {
        const s = getComputedStyle(c);
        [ink, live, faint, colours] = [s.color, s.accentColor, s.caretColor, Date.now()];
      }
      g.setTransform(k, 0, 0, k, 0, 0);
      g.clearRect(0, 0, w, h);
      at += (e.n / PER_BAR - at) * .25;
      readTo += (e.covered - readTo) * .16;
      const bar = (x, y, col, a) => { g.globalAlpha = a; g.fillStyle = col; g.beginPath(); g.roundRect(x, (h - y) / 2, THICK, y, THICK / 2); g.fill(); };
      for (let i = Math.floor(at); i > at - w / STEP - 1; i--) {
        const x = w - (at - i) * STEP - THICK, v = e.bars[i] || 0;
        const loud = Math.min(1, Math.max(0, (v - .004) * 7) ** .55);
        const tall = THICK + (h - THICK) * loud * Math.min(1, Math.max(0, (at - i) / 1.5));
        if (tall < THICK + 1) { bar(x, THICK, faint, i < 0 ? .35 : .7); continue; }
        const done = Math.min(1, Math.max(0, (readTo - i * PER_BAR) / 12));
        if (done < 1) bar(x, tall, live, 1 - done * .999);
        if (done > 0) bar(x, tall, ink, done);
      }
      const now = d.phase === "on" ? Math.min(1, (e.bars.at(-1) || 0) * 8) : 0;
      glow += (now - glow) * (now > glow ? .4 : .1);
      box?.style.setProperty("--lvl", glow.toFixed(3));
      const t = clock(e.seconds);
      if (tm.current.textContent !== t) tm.current.textContent = t;
    };
    draw();
    return () => { cancelAnimationFrame(raf); box?.style.removeProperty("--lvl"); };
  }, []);
  return html`<canvas class="dwave" ref=${cv} aria-hidden="true"></canvas><span class="dtm" ref=${tm}>0:00</span>`;
}

export function DictBar({ d, sendLabel = "Send" }) {
  const stuck = d.phase === "stuck", ending = d.phase === "ending", trouble = d.d?.trouble;
  return html`<div class="dbar ${d.phase}">
    <button type="button" class="btn quiet icon" aria-label="Discard what you said" title="Discard what you said" onClick=${() => d.drop()}>${icon("x")}</button>
    ${stuck ? html`<span class="dmsg" role="alert" title=${trouble}><b>The last words aren't written yet.</b> <span>${trouble}</span></span>
        <button type="button" class="btn" onClick=${() => d.finished()}>Leave them out</button><button type="button" class="btn primary" onClick=${() => d.done(d.then)}>Try again</button>`
      : html`<${Wave} d=${d} />${trouble && html`<span class="dmsg slim" role="status" title=${trouble}>Trying again</span>`}
        <button type="button" class="btn ddone" disabled=${ending} aria-busy=${ending && d.then !== "send"} aria-label="Stop dictating" title="Stop and keep the words in the box (esc)" onClick=${() => d.done()}>${icon("mic")}<span>Done</span></button>
        <button type="button" class="btn primary send" disabled=${ending && d.then === "send"} aria-busy=${ending && d.then === "send"} title=${`${sendLabel} (enter)`} onClick=${() => d.done("send")}>${icon("send")}<span>${sendLabel}</span></button>`}
  </div>`;
}
