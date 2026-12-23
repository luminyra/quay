import assert from "node:assert/strict";
import { test } from "node:test";

import type { Item, Spec } from "./api.ts";
import { pathOf, readAddress, resolve } from "./match.ts";

const route = (name: string, match: Spec, more: Spec = {}): Item => ({ kind: "route", name, version: 1, spec: { name, match, ...more } });
const routes = [
  route("root", { prefix: "/" }),
  route("api", { hosts: ["api.example.com"], prefix: "/v1/" }),
  route("orders", { hosts: ["api.example.com"], prefix: "/v1/orders" }),
  route("order", { hosts: ["api.example.com"], path: "/v1/orders/{id}" }),
  route("export", { hosts: ["api.example.com"], path: "/v1/orders/export", methods: ["POST"] }),
  route("wild", { hosts: ["*.example.com"], prefix: "/" }),
  route("deep", { hosts: ["*.eu.example.com"], prefix: "/" }),
  route("beta", { hosts: ["api.example.com"], prefix: "/v1/orders", headers: [{ name: "x-beta" }] }),
  route("down", { hosts: ["down.example.com"], prefix: "/" }, { priority: 10 }),
];
const at = (text: string) => resolve(readAddress(text)!, routes);

test("an address is read with or without its method and scheme", () => {
  assert.deepEqual(readAddress("post https://API.example.com:8443/v1/orders?x=1"), { method: "POST", host: "api.example.com", path: "/v1/orders" });
  assert.deepEqual(readAddress("api.example.com/"), { method: "GET", host: "api.example.com", path: "/" });
  for (const no of ["api.example.com", "orders", "/v1/orders", ""]) assert.equal(readAddress(no), undefined);
});

test("the route is the one the gateway would pick", () => {
  assert.equal(at("https://api.example.com/v1").route?.name, "api");
  assert.equal(at("https://api.example.com/v1x").route?.name, "wild");
  assert.equal(at("https://api.example.com/v1/orders/7").route?.name, "order");
  assert.equal(at("https://api.example.com/v1/orders/7/lines").route?.name, "orders");
  assert.equal(at("https://api.example.com/v1/orders/export").route?.name, "order");
  assert.equal(at("POST https://api.example.com/v1/orders/export").route?.name, "export");
  assert.equal(at("https://a.eu.example.com/x").route?.name, "deep");
  assert.equal(at("https://b.example.com/x").route?.name, "wild");
  assert.equal(at("https://example.org/x").route?.name, "root");
});

test("what hangs on a header or a method is said", () => {
  assert.deepEqual(at("https://api.example.com/v1/orders").conditional.map((r) => r.name), ["beta"]);
  assert.deepEqual(resolve(readAddress("https://api.example.com/v1/orders/export")!, [routes[4]]), { route: undefined, methods: ["POST"], conditional: [] });
});

test("a pattern is written as people write it", () => {
  assert.deepEqual(routes.slice(0, 4).map((r) => pathOf(r.spec)), ["/*", "/v1/*", "/v1/orders/*", "/v1/orders/{id}"]);
});
