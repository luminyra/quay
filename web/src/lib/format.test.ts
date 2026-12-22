import assert from "node:assert/strict";
import { test } from "node:test";

import { formatIn, relative, shortSHA, when } from "./format.ts";

test("relative says how long ago", () => {
  const now = Date.parse("2026-03-01T12:00:00Z");
  assert.match(relative("2026-03-01T11:58:00Z", now), /2/);
  assert.equal(relative(undefined, now), "—");
});

test("when leaves out today's date", () => {
  const now = new Date("2026-03-01T12:00:00");
  assert.doesNotMatch(when("2026-03-01T09:30:00", now), /Mar|3\/1/);
  assert.equal(when("not a time", now), "not a time");
});

test("shortSHA keeps twelve characters", () => {
  assert.equal(shortSHA("6c47829b63d677962f14b432db311bebe9e287198ab5f44821b0b837f187723f"), "6c47829b63d6");
  assert.equal(shortSHA(""), "—");
});

test("dates follow the console's language and keep the browser's region", () => {
  const now = new Date("2026-03-20T12:00:00");
  formatIn("zh", "en-US");
  assert.match(when("2026-03-01T09:30:00", now), /3月1日/);
  assert.match(relative("2026-03-20T11:58:00", now.getTime()), /分钟/);
  formatIn("en", "en-GB");
  assert.match(when("2026-03-01T09:30:00", now), /1 Mar/);
  formatIn("en", "en-US");
  assert.match(when("2026-03-01T09:30:00", now), /Mar 1/);
});
