import assert from "node:assert/strict";
import { test } from "node:test";

import { specToTOML, tomlToSpec } from "./toml.ts";

test("a spec goes to TOML and back", () => {
  const spec = { plugins: { auth: { public: true }, rate_limit: { per_ip: { rate: 5, burst: 10 } } }, name: "echo-rest", cluster: "echo", timeout: "5s", split: [{ cluster: "a", weight: 95 }, { cluster: "b", weight: 5 }] };
  const text = specToTOML(spec);
  assert.match(text, /^name = "echo-rest"/);
  assert.deepEqual(tomlToSpec(text), spec);
});

test("dates come back as RFC 3339 strings", () => {
  assert.deepEqual(tomlToSpec("expires_at = 2027-01-01T00:00:00Z"), { expires_at: "2027-01-01T00:00:00.000Z" });
});

test("bad TOML says where", () => {
  assert.throws(() => tomlToSpec("name = "), /invalid value/);
});
