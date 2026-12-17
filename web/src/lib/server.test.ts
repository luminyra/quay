import assert from "node:assert/strict";
import { test } from "node:test";

import { serverURL } from "./server.ts";

test("serverURL keeps a server's path as a prefix", () => {
  const page = "https://console.example.com/";
  assert.equal(new URL("v1/me", serverURL("https://control.example.com", page)).href, "https://control.example.com/v1/me");
  assert.equal(new URL("v1/me", serverURL("https://example.com/gw", page)).href, "https://example.com/gw/v1/me");
  assert.equal(new URL("v1/me", serverURL("/gw/", page)).href, "https://console.example.com/gw/v1/me");
});
