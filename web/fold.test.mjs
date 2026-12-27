import { test } from "node:test";
import assert from "node:assert/strict";
import { halfAlong, layoutFor, seamFor, typingFor } from "./fold.js";

test("the width alone picks the layout, and only on touch", () => {
  assert.equal(layoutFor(416, true), "closed");
  assert.equal(layoutFor(408, true), "closed");
  assert.equal(layoutFor(616, true), "upright");
  assert.equal(layoutFor(816, true), "wide");
  assert.equal(layoutFor(1180, true), null);
  assert.equal(layoutFor(616, false), null);
});

test("the seam is the hinge when it crosses the window, else the middle", () => {
  assert.deepEqual(seamFor(null, 816, 560), { x: 408, y: 280, gap: 0 });
  assert.deepEqual(seamFor({ vertical: true, x: 400, gap: 4 }, 816, 560), { x: 400, y: 280, gap: 4 });
  assert.deepEqual(seamFor({ vertical: false, y: 378 }, 616, 760), { x: 308, y: 378, gap: 0 });
  assert.equal(seamFor({ vertical: true, x: 20 }, 408, 560).x, 204);
});

test("half folded counts only along the line the layout splits on", () => {
  assert.equal(halfAlong("wide", { half: true, vertical: true }), true);
  assert.equal(halfAlong("wide", { half: true, vertical: false }), false);
  assert.equal(halfAlong("upright", { half: true, vertical: false }), true);
  assert.equal(halfAlong("wide", null), false);
});

test("typing is a field in use and a window the keyboard shortened", () => {
  assert.equal(typingFor(290, 560, true), true);
  assert.equal(typingFor(560, 560, true), false);
  assert.equal(typingFor(290, 560, false), false);
});
