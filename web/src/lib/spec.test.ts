import assert from "node:assert/strict";
import { test } from "node:test";

import { applyPatch, durationPattern, get, isEmpty, mergeRows, num, referencePattern, splitList, str, strs } from "./spec.ts";

const route = { name: "orders", cluster: "orders", match: { prefix: "/v1/orders" }, plugins: { auth: { providers: ["users"] }, cache: { ttl: "30s" } }, retry: { attempts: 2 } };

test("get reads a dotted path", () => {
  assert.equal(get(route, "match.prefix"), "/v1/orders");
  assert.equal(get(route, "match.path"), undefined);
  assert.equal(str(route, "retry.attempts"), "2");
  assert.deepEqual(strs(route, "plugins.auth.providers"), ["users"]);
  assert.deepEqual(strs(route, "nope.list"), []);
});

test("applyPatch sets and removes, keeping keys it does not touch", () => {
  const out = applyPatch(route, { "match.prefix": "", "match.path": "/v1/orders/{id}", "plugins.auth.providers": [], "plugins.auth.public": true, timeout: "5s" });
  assert.deepEqual(out, { name: "orders", cluster: "orders", match: { path: "/v1/orders/{id}" }, plugins: { auth: { public: true }, cache: { ttl: "30s" } }, retry: { attempts: 2 }, timeout: "5s" });
  assert.deepEqual(route.match, { prefix: "/v1/orders" }, "the original is left alone");
});

test("applyPatch drops tables a removal empties, and creates none for nothing", () => {
  const out = applyPatch(route, { "plugins.auth.providers": undefined, "plugins.cors.allowed_origins": [], "retry.attempts": "" });
  assert.deepEqual(out, { name: "orders", cluster: "orders", match: { prefix: "/v1/orders" }, plugins: { cache: { ttl: "30s" } } });
});

test("mergeRows keeps the fields a form does not show", () => {
  const before = [{ address: "a:1", weight: 2, zone: "z1" }, { address: "b:1" }];
  assert.deepEqual(mergeRows(before, [{ address: "b:1", weight: 3 }, { address: "c:1", weight: "" }], "address"), [{ address: "b:1", weight: 3 }, { address: "c:1" }]);
  assert.deepEqual(mergeRows(before, [{ address: "a:1", weight: 5, zone: "" }], "address"), [{ address: "a:1", weight: 5 }]);
});

test("lists, numbers and empties", () => {
  assert.deepEqual(splitList(" GET, POST\nPUT  "), ["GET", "POST", "PUT"]);
  assert.equal(num(""), undefined);
  assert.equal(num("1.5"), 1.5);
  assert.equal(num("x"), undefined);
  assert.ok(isEmpty({}) && isEmpty([]) && isEmpty("") && !isEmpty(0) && !isEmpty(false));
});

test("durations and secret references", () => {
  for (const d of ["5s", "1m30s", "250ms", "1.5h"]) assert.match(d, durationPattern);
  for (const d of ["5", "s", "5 s", "-1s"]) assert.doesNotMatch(d, durationPattern);
  assert.match("${HMAC_SECRET}", referencePattern);
  assert.doesNotMatch("hunter2", referencePattern);
  assert.doesNotMatch("${1BAD}", referencePattern);
});
