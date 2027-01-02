import { logged, onLine } from "./call-log.js";
import { rms, voiceTap } from "./ears.js";

const OUT_RATE = 24000;
const FACE = { state: "listening", hearing: "", you: "", said: "", tool: "", line: "assistant", title: "", person: "", background: "", moving: false, knock: "", lang: "", log: [] };
const TAIL_MS = 250;
const WHY = { busy: "the line is busy", nobody: "nobody is there to answer", gone: "the call is over", lost: "connection lost", hangup: "hung up" };

const LEFT = "atc.callLeft";
const remembered = () => { try { return localStorage.getItem("atc.callPtt") === "1"; } catch { return false; } };

let st = { phase: "idle", since: 0, muted: false, why: "", ptt: remembered(), talking: false, reason: "", muffled: false };
let face = FACE;
const subs = new Set();
const emit = () => subs.forEach((f) => f());
const set = (p) => { st = { ...st, ...p }; emit(); };

let bell = null, heard = null;
let ctx, mic, up, down, ears, voice, ws, live = false, lostAt = 0, closed = true, stats = {}, timers = [], lock = null, sink = null, tail = 0, held = false;
const closedMic = () => st.muted || (st.ptt && !st.talking && !tail);
const applyMic = () => up?.port.postMessage({ quiet: closedMic() });


export const Call = {
  get: () => st,
  face: () => face,
  live: () => st.phase === "ringing" || st.phase === "calling" || st.phase === "active",
  subscribe(f) { subs.add(f); return () => subs.delete(f); },
  levels: () => [closedMic() ? 0 : rms(ears), voice?.level() || 0],
  speech: () => voice?.speech() || [0, 0, 0],
  /** Where the speaker is in the call's sound, in ms, as the talker numbers it ("at"); -1 when nothing is playing. */
  playing() {
    const since = heard && ctx ? ctx.currentTime - (ctx.outputLatency || 0) - heard.when : 1;
    return since < 1 ? heard.playing * 20 + since * 1000 : -1;
  },
  supported: () => !!(navigator.mediaDevices?.getUserMedia && window.AudioWorkletNode && window.WebSocket),

  async dial() {
    if (Call.live()) return;
    begin("calling");
    if (!(await connect())) return;
    open("call");
    timers.push(setTimeout(() => st.phase === "calling" && hangup("no answer"), 20000));
  },

  /** A call to the user: this page rings it beside the phone, and whichever answers first has it. here: they used this
   * page moments ago, so the call has reached them and the hub doesn't fall back to the SIM line. */
  ring(reason, here) {
    if (Call.live() || !Call.supported()) return false;
    begin("ringing", reason);
    open("ring-here", { here });
    ringBell();
    timers.push(setTimeout(() => st.phase === "ringing" && end("missed"), 60000));
    return true;
  },

  async answer() {
    if (st.phase !== "ringing") return;
    silence();
    set({ phase: "calling" });
    if (await connect()) send({ cmd: "accept" });
  },

  hangup: () => hangup(st.phase === "ringing" ? "declined" : "you hung up"),


  mute() {
    if (st.ptt) return;
    set({ muted: !st.muted });
    applyMic();
  },

  togglePtt() {
    if (st.talking) letGo();
    set({ ptt: !st.ptt, muted: false });
    try { localStorage.setItem("atc.callPtt", st.ptt ? "1" : "0"); } catch {}
    applyMic();
  },

  press() {
    if (!st.ptt || st.talking || st.phase !== "active") return;
    const stillOpen = tail;
    clearTimeout(tail);
    tail = 0;
    set({ talking: true });
    applyMic();
    if (stillOpen) return;
    down?.port.postMessage("flush");
    send({ cmd: "talk-down" });
  },

  release() {
    if (!st.talking) return;
    tail = setTimeout(letGo, TAIL_MS);
    set({ talking: false });
  },

  interrupt() {
    if (!["speaking", "thinking", "tool"].includes(face.state)) return;
    send({ cmd: "interrupt" });
    down?.port.postMessage("flush");
  },
};

function begin(phase, reason = "") {
  face = FACE;
  held = false;
  set({ phase, since: 0, muted: false, why: "", talking: false, reason, muffled: false });
  closed = false;
  live = false;
  lostAt = 0;
}

async function connect() {
  try {
    ctx = new AudioContext({ latencyHint: "interactive" });
    ctx.resume();
    mic = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } });
    await ctx.audioWorklet.addModule("call-worklet.js");
    if (closed) return teardown();
    const src = ctx.createMediaStreamSource(mic);
    up = new AudioWorkletNode(ctx, "call-up", { numberOfInputs: 1, numberOfOutputs: 1, channelCount: 1, channelCountMode: "explicit" });
    up.port.onmessage = (e) => {
      if (e.data === "closed") return st.talking || send({ cmd: "talk-up" });
      if (live && ws?.readyState === 1) ws.send(e.data);
    };
    applyMic();
    ears = new AnalyserNode(ctx, { fftSize: 1024 });
    src.connect(new BiquadFilterNode(ctx, { type: "lowpass", frequency: 7000 })).connect(up).connect(ctx.destination);
    src.connect(ears);
    down = new AudioWorkletNode(ctx, "call-down", { numberOfInputs: 0, numberOfOutputs: 1, outputChannelCount: [1] });
    down.port.onmessage = ({ data: d }) => {
      if (d.playing == null) stats = d;
      else heard = d;
    };
    voice = voiceTap(ctx, down);
  } catch (e) {
    return end({ NotAllowedError: "no microphone permission", NotFoundError: "no microphone found" }[e.name] || e.message || String(e)), false;
  }
  play(down);
  timers.push(setInterval(report, 10000));
  return true;
}

function ringBell() {
  try {
    bell = new AudioContext();
    for (let t = bell.currentTime + .05, stop = t + 60; t < stop; t += 1.5)
      for (const [at, frequency] of [[0, 587.33], [.34, 440]]) {
        const g = new GainNode(bell, { gain: 0 });
        g.gain.setTargetAtTime(.08, t + at, .004);
        g.gain.setTargetAtTime(0, t + at + .012, .38);
        g.connect(bell.destination);
        const o = new OscillatorNode(bell, { frequency });
        o.connect(g);
        o.start(t + at);
        o.stop(t + at + 1.6);
      }
  } catch {}
}

function silence() {
  bell?.close().catch(() => {});
  bell = null;
}

function letGo() {
  clearTimeout(tail);
  tail = 0;
  if (st.talking) set({ talking: false });
  up?.port.postMessage({ quiet: closedMic(), ack: true });
}

function play(node) {
  const dest = ctx.createMediaStreamDestination();
  node.connect(dest);
  sink = new Audio();
  sink.srcObject = dest.stream;
  sink.play().catch(() => node.connect(ctx.destination));
}

function open(hello, more) {
  const w = new WebSocket(`${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/api/call/line`);
  w.binaryType = "arraybuffer";
  ws = w;
  w.onopen = () => w.send(JSON.stringify({ cmd: hello, out_rate: OUT_RATE, ...more }));
  w.onmessage = (e) => {
    if (w !== ws) return;
    if (typeof e.data !== "string") return down?.port.postMessage(e.data, [e.data]);
    let o;
    try { o = JSON.parse(e.data); } catch { return; }
    if (o.event === "active") {
      live = true;
      lostAt = 0;
      const again = st.phase === "active" || held;
      unhold();
      if (st.phase !== "active") {
        set({ phase: "active", since: st.since || Date.now() });
        wake();
      }
      if (again && st.ptt && !tail) send({ cmd: st.talking ? "talk-down" : "talk-up" });
    } else if (o.event === "ended") end(WHY[o.why] || o.why || "ended");
    else if (o.event === "persona") persona(o);
    else if (o.event === "at") down?.port.postMessage({ at: o.n });
  };
  w.onclose = (e) => dropped(w, e.reason || "line closed");
}

function dropped(w, why) {
  if (closed || w !== ws) return;
  if (!live) return end(why);
  const now = Date.now();
  if (!lostAt) lostAt = now;
  if (now - lostAt > 8000) return end("connection lost");
  timers.push(setTimeout(() => !closed && open("resume"), 1000));
}

function persona(o) {
  const has = (k) => k in o, first = face.lang;
  face = {
    state: o.state || face.state,
    hearing: has("hearing") ? o.hearing || "" : has("you") ? "" : face.hearing,
    again: has("hearing") ? !!o.again : face.again,
    you: has("you") ? o.you : face.you,
    said: has("said") ? o.said : face.said,
    tool: o.tool || face.tool,
    line: o.line || face.line,
    title: has("title") ? o.title : face.title,
    person: has("person") ? o.person : face.person,
    background: has("background") ? o.background : face.background,
    moving: has("moving") ? o.moving : face.moving,
    knock: has("knock") ? o.knock : face.knock,
    lang: o.lang || face.lang,
    log: face.log,
  };
  face.log = logged(face.log, o, onLine(face));
  if (o.lang && !first) try { localStorage.setItem("atc.callLang", o.lang); } catch {}
  emit();
}

const send = (o) => ws?.readyState === 1 && ws.send(JSON.stringify(o));

function report() {
  if (!live) return;
  const aec = mic?.getAudioTracks()[0]?.getSettings().echoCancellation;
  send({ cmd: "stats", ...stats, ptt: st.ptt, route: "browser", aec: aec === undefined ? "unknown" : aec ? "on" : "off", client: "web" });
}

function hangup(why) {
  report();
  send({ cmd: "hangup" });
  end(why);
}

function end(why) {
  if (closed && st.phase === "ended") return;
  report();
  teardown();
  set({ phase: "ended", why });
}

function teardown() {
  silence();
  closed = true;
  live = false;
  timers.forEach((t) => (clearTimeout(t), clearInterval(t)));
  timers = [];
  clearTimeout(tail);
  tail = 0;
  st = { ...st, talking: false };
  ws?.close(1000);
  ws = null;
  mic?.getTracks().forEach((t) => t.stop());
  sink?.pause();
  ctx?.close();
  ctx = mic = up = down = ears = voice = sink = heard = null;
  lock?.release().catch(() => {});
  lock = null;
}

async function wake() {
  if (closed || document.visibilityState !== "visible") return;
  lock = await navigator.wakeLock?.request("screen").catch(() => null);
}

document.addEventListener("visibilitychange", () => st.phase === "active" && (!lock || lock.released) && wake());
addEventListener("keyup", (e) => e.key === " " && Call.release());
addEventListener("blur", () => Call.release());
/** Leaving with the call on (a reload, mostly) holds it rather than hanging up: the call line keeps a dropped call
 * for a few seconds (APP_GRACE in voice/call.py), and a page that loads within them picks it up with resume. */
addEventListener("pagehide", () => {
  if (st.phase === "ringing") return teardown();
  if (!Call.live()) return;
  if (st.phase !== "active") return hangup("you left");
  send({ cmd: "hold" });
  try { sessionStorage.setItem(LEFT, JSON.stringify({ at: Date.now(), since: st.since, face })); } catch {}
  teardown();
  st = { ...st, phase: "idle" };
});
addEventListener("pageshow", (e) => e.persisted && rejoin());

async function rejoin() {
  let left;
  try { left = JSON.parse(sessionStorage.getItem(LEFT)); sessionStorage.removeItem(LEFT); } catch {}
  if (!left || Date.now() - left.at > 6000 || !Call.supported()) return;
  begin("calling", "rejoining");
  face = { ...FACE, ...left.face };
  st = { ...st, since: left.since };
  held = true;
  if (!(await connect())) return;
  if (ctx.state !== "running") {
    set({ muffled: true });
    const hear = () => ctx?.resume().then(() => {
      sink?.play().catch(() => {});
      down?.port.postMessage("flush");
      set({ muffled: false });
      unhold();
    }, () => {});
    for (const e of ["pointerdown", "keydown"]) addEventListener(e, hear, { once: true, capture: true });
  }
  open("resume");
}
rejoin();

function unhold() {
  if (!held || !live || ctx?.state !== "running") return;
  held = false;
  send({ cmd: "unhold" });
}
