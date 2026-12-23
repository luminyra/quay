import assert from "node:assert/strict";
import { test } from "node:test";

import { difference, fields, type Named, share, written } from "./changes.ts";

const route = (name: string, more: object): Named => ({ kind: "route", name, spec: { name, match: { hosts: ["a.example.com"], prefix: `/${name}` }, ...more } });
const cluster = (name: string, ...addresses: string[]): Named => ({ kind: "cluster", name, spec: { name, endpoints: addresses.map((address) => ({ address })) } });

test("fields names each setting that differs, and a list or a table of one side as one", () => {
  const before = { cluster: "a", timeout: "5s", plugins: { rate_limit: { per_ip: { rate: 5, burst: 20 } }, auth: { public: true } } };
  const after = { split: [{ cluster: "a", weight: 90 }, { cluster: "b", weight: 10 }], timeout: "5s", plugins: { rate_limit: { per_ip: { rate: 10, burst: 20 } }, auth: { public: true }, cache: { ttl: "5m" } } };
  assert.deepEqual(fields(before, after), [
    { path: "cluster", before: "a", after: undefined },
    { path: "plugins.rate_limit.per_ip.rate", before: 5, after: 10 },
    { path: "plugins.cache", before: undefined, after: { ttl: "5m" } },
    { path: "split", before: undefined, after: after.split },
  ]);
  assert.deepEqual(fields(before, structuredClone(before)), []);
});

test("a value is written in a line", () => {
  assert.equal(written([{ cluster: "a", weight: 90 }, { cluster: "b", weight: 10 }]), "a 90, b 10");
  assert.equal(written([{ address: "10.0.0.1:80" }, { address: "10.0.0.2:80", zone: "b" }]), "10.0.0.1:80, address 10.0.0.2:80 zone b");
  assert.equal(written(["GET", "POST"]), "GET, POST");
  assert.equal(written(false), "false");
});

test("difference keeps the ways that a change touches, with their shares before and after", () => {
  const was = [route("moved", { cluster: "a" }), route("dropped", { cluster: "a" }), route("still", { cluster: "c" }), route("behind", { cluster: "d" }), cluster("a", "1:1"), cluster("c", "3:1"), cluster("d", "4:1")];
  const is = [route("moved", { split: [{ cluster: "a", weight: 90 }, { cluster: "b", weight: 10 }] }), route("still", { cluster: "c" }), route("behind", { cluster: "d" }), cluster("a", "1:1"), cluster("b", "2:1"), cluster("c", "3:1"), cluster("d", "4:2")];
  const d = difference(was, is, [
    { kind: "route", name: "moved", change: "modified" },
    { kind: "route", name: "dropped", change: "removed" },
    { kind: "cluster", name: "b", change: "added" },
    { kind: "cluster", name: "d", change: "modified" },
  ]);
  const place = Object.fromEntries(d.places.map((p) => [p.place.id, p.change]));
  assert.deepEqual(place, {
    "host:a.example.com": undefined, "route:moved": "modified", "route:behind": undefined, "route:dropped": "removed",
    "cluster:a": undefined, "cluster:b": "added", "cluster:d": "modified",
    "endpoint:a/1:1": undefined, "endpoint:b/2:1": "added", "endpoint:d/4:2": "added", "endpoint:d/4:1": "removed",
  });
  // A host that other routes still have, or had, neither goes nor comes.
  const on = (host: string, name: string) => route(name, { cluster: "c", match: { hosts: [host], prefix: "/" } });
  const gone = difference([on("x.test", "one"), on("x.test", "two"), on("y.test", "three"), cluster("c", "3:1")], [on("x.test", "one"), cluster("c", "3:1")], [{ kind: "route", name: "two", change: "removed" }, { kind: "route", name: "three", change: "removed" }]);
  assert.deepEqual(gone.places.filter((p) => p.place.kind === "host").map((p) => [p.place.id, p.change]), [["host:x.test", undefined], ["host:y.test", "removed"]]);
  const way = (from: string, to: string) => d.ways.find((w) => w.from === from && w.to === to)!;
  const moved = way("route:moved", "cluster:a");
  assert.deepEqual([moved.change, share(moved.before!), share(moved.after!)], ["modified", 100, 90]);
  assert.equal(way("route:moved", "cluster:b").change, "added");
  assert.equal(way("route:dropped", "cluster:a").change, "removed");
  assert.equal(way("route:behind", "cluster:d").change, undefined);
});
