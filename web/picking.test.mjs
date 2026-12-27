import assert from "node:assert/strict";
import { test } from "node:test";
import { picking, watchPicking } from "./picking.js";

test("a file field holds reloads back until its files had time to upload, or it was cancelled", (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: 1_000_000 });
  const page = new EventTarget();
  const on = (name, type = "file") => {
    const e = new Event(name);
    Object.defineProperty(e, "target", { value: { type } });
    page.dispatchEvent(e);
  };
  watchPicking(page);
  on("click", "checkbox");
  assert.equal(picking(), false);
  on("click");
  t.mock.timers.tick(3600_000);
  assert.equal(picking(), true);
  on("change");
  assert.equal(picking(), true);
  t.mock.timers.tick(61_000);
  assert.equal(picking(), false);
  on("click");
  on("cancel");
  assert.equal(picking(), false);
});
