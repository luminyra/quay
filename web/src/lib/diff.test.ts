import assert from "node:assert/strict";
import { test } from "node:test";

import { parseDiff } from "./diff.ts";

test("parseDiff numbers the lines of each side", () => {
  const d = parseDiff('--- revision 1\n+++ draft\n@@ -3,3 +3,4 @@\n name = "echo"\n-timeout = "5s"\n+timeout = "10s"\n+retry = {attempts = 2}\n cluster = "echo"\n');
  assert.equal(d.from, "revision 1");
  assert.equal(d.to, "draft");
  assert.equal(d.added, 2);
  assert.equal(d.removed, 1);
  assert.deepEqual(d.hunks[0].lines, [
    { kind: "context", text: 'name = "echo"', old: 3, new: 3 },
    { kind: "del", text: 'timeout = "5s"', old: 4 },
    { kind: "add", text: 'timeout = "10s"', new: 4 },
    { kind: "add", text: "retry = {attempts = 2}", new: 5 },
    { kind: "context", text: 'cluster = "echo"', old: 5, new: 6 },
  ]);
});

test("a new document starts at line 1", () => {
  const d = parseDiff("--- revision 0\n+++ revision 1\n@@ -0,0 +1,2 @@\n+a\n+\n");
  assert.deepEqual(d.hunks[0].lines, [
    { kind: "add", text: "a", new: 1 },
    { kind: "add", text: "", new: 2 },
  ]);
});

test("no changes, no hunks", () => {
  assert.deepEqual(parseDiff(""), { from: "", to: "", hunks: [], added: 0, removed: 0 });
});
