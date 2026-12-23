import assert from "node:assert/strict";
import { test } from "node:test";

import type { Item, Kind, Spec } from "./api.ts";
import { topology } from "./topology.ts";

const item = (kind: Kind, name: string, spec: Spec, more: Partial<Item> = {}): Item => ({ kind, name, version: 1, spec: { name, ...spec }, ...more });
const items = [
  item("cluster", "api", { endpoints: [{ address: "10.0.0.1:80", weight: 3 }, { address: "10.0.0.2:80" }] }),
  item("cluster", "found", { discovery: { discoverer: "consul", service: "orders" } }),
  item("cluster", "idle", { endpoints: [{ address: "10.0.0.9:80" }] }),
  item("route", "all", { match: { prefix: "/" }, cluster: "api" }),
  item("route", "split", { match: { hosts: ["a.example.com", "b.example.com"], prefix: "/v1" }, split: [{ cluster: "api", weight: 90 }, { cluster: "found", weight: 10 }], canary: [{ cluster: "found", when: { orgs: ["x"] } }] }),
  item("route", "lost", { match: { hosts: ["a.example.com"], path: "/lost" }, cluster: "nowhere" }),
  item("route", "gone", { match: { hosts: ["a.example.com"], path: "/gone" }, cluster: "api" }, { change: "removed" }),
];
const t = topology(items, [{ kind: "route", name: "lost", field: "cluster", message: "not defined" }]);
const way = (from: string, to: string) => t.ways.find((w) => w.from === from && w.to === to);

test("a route comes from each of its hosts, or from any, which is last", () => {
  assert.deepEqual(t.places.flatMap((p) => (p.kind === "host" ? [[p.host, p.routes]] : [])), [["a.example.com", 2], ["b.example.com", 1], ["*", 1]]);
  assert.ok(way("host:*", "route:all"));
  assert.ok(way("host:b.example.com", "route:split"));
});

test("a split goes by its shares, and a canary to the same cluster is the same way", () => {
  assert.deepEqual([way("route:split", "cluster:api")?.percent, way("route:split", "cluster:found")?.percent], [90, 10]);
  assert.equal(way("route:split", "cluster:found")?.canary, true);
});

test("what passes a cluster is what its endpoints share", () => {
  assert.equal(way("cluster:api", "endpoint:api/10.0.0.1:80")?.value, (1.9 * 3) / 4);
  assert.equal(way("cluster:idle", "endpoint:idle/10.0.0.9:80")?.value, 0);
  assert.equal(way("cluster:found", "endpoint:found/discovery")?.value, 0.1);
});

test("a cluster nobody defined is there without an item, with the problem at its route", () => {
  const lost = t.places.find((p) => p.id === "cluster:nowhere");
  assert.ok(lost?.kind === "cluster" && !lost.item);
  const route = t.places.find((p) => p.id === "route:lost");
  assert.equal(route?.kind === "route" && route.problems.length, 1);
  assert.equal(way("route:gone", "cluster:api")?.removed, true);
});
