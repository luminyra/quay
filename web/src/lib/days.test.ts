import assert from "node:assert/strict";
import { test } from "node:test";

import { span } from "./days.ts";

test("span covers both days whole, in the browser's time zone", () => {
  const s = span("2026-12-01", "2026-12-01");
  assert.equal(s.from, new Date(2026, 11, 1).toISOString());
  assert.equal(s.to, new Date(2026, 11, 2).toISOString());
  assert.deepEqual(span("", undefined), { from: undefined, to: undefined });
  assert.deepEqual(span("yesterday", "2026-1-1"), { from: undefined, to: undefined });
});
