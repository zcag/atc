import test from "node:test";
import assert from "node:assert/strict";
import { extended, logged, onLine, saidOn, superseded, yours } from "./call-log.js";

test("sentences in a row are one turn, with the speaker changing the turn", () => {
  let log = [];
  for (const o of [{ you: "hi" }, { said: "One." }, { said: "Two." }, { you: "more" }, { said: "Three." }]) log = logged(log, o, "assistant");
  assert.deepEqual(log.map((t) => [t.by, t.parts]), [["you", ["hi"]], ["it", ["One.", "Two."]], ["you", ["more"]], ["it", ["Three."]]]);
});

test("events carrying no words leave the log alone, so a moved line keeps what was said", () => {
  const log = logged([], { said: "One." }, "assistant");
  assert.equal(logged(log, { state: "thinking" }, "assistant"), log);
  assert.equal(logged(log, { said: "", you: "", line: "tracker" }, "tracker"), log);
});

test("a new agent on the line starts its own turn", () => {
  const log = logged(logged([], { said: "Moving you." }, "assistant"), { said: "Hello." }, "tracker");
  assert.deepEqual(log.map((t) => t.who), ["assistant", "tracker"]);
});

test("a long call keeps the latest turns and leaves the earlier log untouched", () => {
  const first = extended([], "you", "you", "first");
  let log = first;
  for (let i = 0; i < 300; i++) log = extended(log, i % 2 ? "you" : "it", i % 2 ? "you" : "assistant", String(i));
  assert.equal(log.length, 200);
  assert.equal(log.at(-1).parts[0], "299");
  assert.deepEqual(first[0].parts, ["first"]);
});

test("an agent's line goes by its title", () => {
  assert.equal(onLine({ line: "assistant", title: "x" }), "assistant");
  assert.equal(onLine({ line: "tracker", title: "Tracker" }), "Tracker");
  assert.equal(onLine({ line: "tracker", title: "" }), "tracker");
});

test("words said on after a pause take the place of the ones before it, past a filler too", () => {
  let log = [];
  for (const o of [{ you: "first" }, { you: "so" }, { said: "Let me see." }, { you: "so what", again: true }, { you: "so what now", again: true }, { said: "This." }]) log = logged(log, o, "assistant");
  assert.deepEqual(log.map((t) => [t.by, t.parts]), [["you", ["first", "so what now"]], ["it", ["Let me see.", "This."]]]);
  assert.deepEqual(yours(log, "so what now then", true)[0].parts, ["first", "so what now then"]);
  assert.deepEqual(yours([], "hi", true), extended([], "you", "you", "hi"));
});

test("a transcript shows a message said on after a pause once, without the answer nobody heard", () => {
  const t = (prompt, steps = 0) => ({ prompt, steps });
  let rows = [{ k: "you", t: t("before") }, { k: "say", text: "Yes." }, { k: "you", key: "y1", t: t("so") }, { k: "say", text: "So" }, { k: "say", text: "Looking", steps: [1] }, { k: "evt" }];
  superseded(rows);
  assert.deepEqual(rows.map((r) => r.k), ["you", "say", "anchor", "steps", "evt"]);
  assert.equal(rows[3].text, "");
  rows = [{ k: "fold", t: t("so") }];
  superseded(rows);
  assert.equal(rows[0].k, "anchor");
  rows = [{ k: "fold", t: t("so", 2) }];
  superseded(rows);
  assert.deepEqual([rows[0].k, rows[0].t.steps], ["fold", 2]);
  superseded([]);
});

test("a turn that opens with all of your last one says it on", () => {
  const you = (prompt, channel = "phone") => ({ k: "you", t: { prompt, channel, steps: 0 } });
  const rows = [you("How many of them left"), { k: "say", text: "Nine." }];
  assert.ok(saidOn(rows, you("how many of them left, and why?").t));
  assert.ok(!saidOn(rows, you("How many of them came back?").t));
  assert.ok(!saidOn(rows, you("How many of them left").t));
  assert.ok(!saidOn([you("yes")], you("yes and no").t));
  assert.ok(!saidOn([you("How many of them left", "atc")], you("How many of them left then").t));
  superseded(rows, "Nine.");
  assert.deepEqual(rows.map((r) => r.k), ["anchor", "say"]);
});
