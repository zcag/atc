import { test } from "node:test";
import assert from "node:assert/strict";
import { Dictate, join, quoted, scratch, wav } from "./dictate.js";

const frame = (v) => new Int16Array(320).fill(v);
const tick = () => new Promise((r) => setTimeout(r));
const seconds = (b) => (b.byteLength - 44) / 32000;

/** Speech is loud frames with short dips, as words have; every request is answered with how many seconds it held. */
function rig(read = async (b) => ({ text: `${seconds(b).toFixed(0)}s`, lang: "en" }), lang = "") {
  const asked = [];
  const d = new Dictate({ lang, read: async (b, lang) => { asked.push({ s: seconds(b), lang }); return read(b, lang, asked.length); }, wait: tick });
  const feed = async (s, loud) => { for (let i = 0; i < s * 50; i++) { d.push(frame(loud && i % 12 ? 4000 : 40)); if (i % 5 === 0) await tick(); } };
  return { d, asked, feed };
}

test("silence is never sent, and finishing it gives nothing", async () => {
  const { d, asked, feed } = rig();
  await feed(30, false);
  assert.equal(await d.finish(), true);
  assert.deepEqual([asked.length, d.said, d.heard], [0, "", false]);
  assert.ok(d.frames.length <= 13);
});

test("words arrive while speaking, and a rest settles them", async () => {
  const { d, asked, feed } = rig();
  await feed(2, true);
  assert.ok(asked.length >= 2 && d.live && !d.said);
  await feed(3, false);
  assert.ok(d.said && !d.live);
});

test("a short pause keeps the sentence in one clip", async () => {
  const { d, feed } = rig();
  await feed(2, true); await feed(.9, false); await feed(2, true);
  assert.equal(d.said, "");
});

test("when a reading already covers the speech, finishing asks for nothing more", async () => {
  const { d, asked, feed } = rig();
  await feed(2, true); await feed(.6, false);
  const n = asked.length;
  await d.finish();
  assert.deepEqual([asked.length, d.live], [n, ""]);
  assert.ok(d.said);
});

test("long speech with no pause is cut, and no audio is skipped", async () => {
  const { d, asked, feed } = rig();
  await feed(45, true);
  await d.finish();
  assert.ok(Math.max(...asked.map((a) => a.s)) < 21);
  assert.equal(d.said.split(" ").length, 3);
  assert.ok(Math.abs(d.said.split(" ").reduce((a, x) => a + parseInt(x), 0) - 45) <= 2);
});

test("the language is asked for again only once a clip long enough gave it", async () => {
  const { asked, feed } = rig();
  await feed(5, true);
  assert.ok(asked.filter((a) => a.s < 3).every((a) => a.lang === ""));
  assert.equal(asked.at(-1).lang, "en");
});

test("a known language gives the first words, and a reading that detects it replaces them", async () => {
  const { d, asked, feed } = rig(async (b, l) => (l === "en" ? { text: "wrong", lang: "en" } : { text: "merhaba", lang: "tr" }), "en");
  await feed(1, true);
  await d.finish();
  assert.deepEqual([asked[0].lang, asked[1].lang, d.said, d.lang], ["en", "", "merhaba", "tr"]);
});

test("a failed reading is tried again with the same words in it", async () => {
  const { d, feed } = rig(async (b, l, n) => { if (n < 3) throw new Error("down"); return { text: "all of it", lang: "en" }; });
  await feed(1, true);
  assert.equal(await d.finish(), true);
  assert.deepEqual([d.said, d.trouble], ["all of it", ""]);
});

test("when it stays down the audio is kept, and finishing again reads it", async () => {
  let up = false;
  const { d, feed } = rig(async () => { if (!up) throw new Error("down"); return { text: "kept", lang: "en" }; });
  await feed(1, true);
  assert.equal(await d.finish(), false);
  assert.equal(d.trouble, "down");
  up = true;
  assert.equal(await d.finish(), true);
  assert.equal(d.said, "kept");
});

test("an empty reading does not take back words already shown", async () => {
  const { d, feed } = rig(async (b, l, n) => ({ text: n === 1 ? "first words" : "", lang: "en" }));
  await feed(3, true);
  await d.finish();
  assert.equal(d.said, "first words");
});

test("join puts one space between, none before punctuation or after a line break", () => {
  assert.deepEqual([join("a", "b"), join("a ", "b"), join("a\n", "b"), join("a", ", b"), join("", "b")], ["a b", "a b", "a\nb", "a, b", "b"]);
});

test("wav has the header a decoder needs", () => {
  const v = new DataView(wav([frame(1), frame(2)]));
  assert.deepEqual([v.byteLength, v.getUint32(24, true), v.getUint32(40, true), v.getInt16(44 + 640, true)], [44 + 1280, 16000, 1280, 2]);
});

test("what is pointed at lands between the words before and after it", async () => {
  const { d, feed } = rig(async (b, l) => ({ text: d.marks.length ? "this part" : d.said ? "is wrong" : "this part", lang: "en" }));
  await feed(1.5, true);
  d.mark(quoted("the header"));
  await feed(1.5, true);
  await d.finish();
  assert.equal(d.said, 'this part "the header" is wrong');
});

test("pointing before saying anything, and right after a pause", async () => {
  const { d, feed } = rig(async () => ({ text: "word", lang: "en" }));
  d.mark('"a"');
  assert.equal(d.said, '"a"');
  await feed(1, true); await feed(.6, false);
  d.mark('"b"');
  await tick();
  assert.equal(d.said, '"a" word "b"');
});

test("a long quote gets lines of its own", () => {
  assert.equal(quoted("one\n\ntwo"), "\n\n> one\n>\n> two\n\n");
  assert.equal(quoted("short"), '"short"');
});

test("scratch that takes back one sentence, and only as a sentence of its own", () => {
  assert.equal(scratch("Fix the header. Make it red. Scratch that. Make it blue."), "Fix the header. Make it blue.");
  assert.equal(scratch("Fix server.go now. Scratch that."), "");
  assert.equal(scratch("I want to scratch that idea."), "I want to scratch that idea.");
});

test("send it, then a rest, says it is over", async () => {
  const { d, feed } = rig(async () => ({ text: "Fix the header. Send it.", lang: "en" }));
  await feed(1, true); await feed(1, false);
  assert.equal(d.over, false);
  await feed(1.6, false);
  assert.deepEqual([d.over, d.said], [true, "Fix the header."]);
});

test("pointing in the middle of a word cuts at the gap beside it, and shows at once", async () => {
  const { d, asked, feed } = rig();
  await feed(1, true); await feed(.12, false); await feed(.1, true);
  d.mark('"x"');
  assert.ok(d.text.endsWith('"x"'));
  await feed(1, true);
  await d.finish();
  const cut = asked.map((a) => a.s).find((s) => s > .95 && s < 1.15);
  assert.ok(cut, JSON.stringify(asked));
  assert.equal(d.said.split('"x"').length, 2);
});
