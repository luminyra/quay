import assert from "node:assert/strict";
import { test } from "node:test";

import { initials, tintAt, tintOf } from "./avatar.ts";

test("eight items in a row have eight tints, and the ninth starts again", () => {
  assert.equal(new Set(Array.from({ length: 8 }, (_, i) => tintAt(i))).size, 8);
  assert.equal(tintAt(8), tintAt(0));
});

test("a key always has the same tint", () => {
  assert.equal(tintOf("01a2a202"), tintOf("01a2a202"));
  assert.match(tintOf(""), /^tint-[1-8]$/);
});

test("initials are of the first two words, or the first letter", () => {
  assert.equal(initials("Priya Raghunathan"), "PR");
  assert.equal(initials("周砚秋"), "周");
  assert.equal(initials(" "), "?");
});
