import test from "node:test";
import assert from "node:assert/strict";
import { wispLinks } from "./wisp.js";

const HOSTS = ["https://inbox.example", "https://mail.example"];

test("links to a conversation, a message, a draft and a GitHub draft", () => {
  assert.deepEqual(wispLinks("see https://inbox.example/now/123 and https://mail.example/inbox/9?m=44&x=1.", HOSTS),
    ["https://inbox.example/now/123", "https://mail.example/inbox/9?m=44"]);
  assert.deepEqual(wispLinks("[the reply](https://inbox.example/todo/5?d=7)", HOSTS), ["https://inbox.example/todo/5?d=7"]);
  assert.deepEqual(wispLinks("https://inbox.example/github/12/", HOSTS), ["https://inbox.example/github/12"]);
  assert.deepEqual(wispLinks("https://inbox.example/drafts?d=3", HOSTS), ["https://inbox.example/drafts?d=3"]);
});

test("other hosts, lists and pages without an id stay plain", () => {
  for (const t of ["https://other.example/now/1", "https://inbox.example/now", "https://inbox.example/accounts", "https://inbox.example/now/12/x", "https://inbox.example/now/abc", "https://inbox.example/drafts", "https://inbox.example/drafts?m=3", ""])
    assert.deepEqual(wispLinks(t, HOSTS), [], t);
  assert.deepEqual(wispLinks("https://inbox.example/now/1", []), []);
});

test("the same item once, and at most three", () => {
  const t = [1, 1, 2, 3, 4, 5].map((n) => `https://inbox.example/now/${n}`).join(" ");
  assert.deepEqual(wispLinks(t, HOSTS), [1, 2, 3].map((n) => `https://inbox.example/now/${n}`));
});
