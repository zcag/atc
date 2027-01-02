import test from "node:test";
import assert from "node:assert/strict";
import { due, place, packet } from "./live.js";

const at = (...ms) => ms.map((m) => ({ ms: m }));

test("a picture waits for its sound, and every one up to it is decoded", () => {
  assert.equal(due(at(1000, 1015, 1066, 1200), 1000), 2);
  assert.equal(due(at(1200), 1000), 0);
  assert.equal(due(at(100, 133, 166), 1000), 3);
});

test("with no sound, or on another clock, pictures show as they come", () => {
  assert.equal(due(at(5, 38, 71), -1), 3);
  assert.equal(due(at(900000, 900033), 1000), 2);
});

test("the portrait fills a phone's width and a wide window's height", () => {
  const [x, y, s] = place(1080, 2340);
  assert.ok(x < 0 && s > 1080 && y > 0 && y + s < 2340);
  assert.deepEqual(place(1600, 900), [350, 0, 900]);
});

test("a message is its moment, whether it stands alone, and the video", () => {
  const b = new Uint8Array([0x10, 0x27, 0, 0, 1, 7, 8]);
  const p = packet(b);
  assert.equal(p.ms, 10000);
  assert.ok(p.whole);
  assert.deepEqual([...p.data], [7, 8]);
});
