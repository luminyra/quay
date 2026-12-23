import type { Item, Problem } from "./api.ts";
import { pathOf } from "./match.ts";
import { get, objs, str, strs } from "./spec.ts";

// What leads where in a configuration: hosts to routes, routes to clusters by
// their shares, and clusters to where they run. One route is one of whatever
// flows; the control plane knows no traffic.

export const anyHost = "*";

export type Place =
  | { id: string; kind: "host"; host: string; routes: number }
  | { id: string; kind: "route"; item: Item; problems: Problem[]; host: string; clusters: string[]; group: string }
  // A cluster without an item is one a route names and nobody defined.
  | { id: string; kind: "cluster"; name: string; item?: Item; problems: Problem[]; routes: number }
  | { id: string; kind: "endpoint"; cluster: string; address: string; discoverer?: string; zone?: string; weight?: number };

export interface Way {
  from: string;
  to: string;
  // value is how many routes go this way, a part of one where it is split.
  value: number;
  // percent is a route's share of its requests, where it is split.
  percent?: number;
  // canary is a rule that sends some requests here whatever the shares.
  canary?: boolean;
  removed?: boolean;
  undefined?: boolean;
}

export interface Topology {
  places: Place[];
  ways: Way[];
  // groups are routes that differ in the last part of their path alone.
  groups: Map<string, { path: string; count: number }>;
}

// targets are the clusters a route sends to, each with its share of 100 where
// there are several.
export function targets(spec: Item["spec"]): { cluster: string; percent?: number }[] {
  const split = objs(spec, "split");
  if (split.length === 0) return str(spec, "cluster") ? [{ cluster: str(spec, "cluster") }] : [];
  const all = split.reduce((n, x) => n + Number(x.weight ?? 0), 0);
  return split.map((x) => ({ cluster: String(x.cluster ?? ""), percent: all ? Math.round((Number(x.weight ?? 0) / all) * 100) : 0 }));
}

const parent = (path: string) => path.replace(/[^/:]*$/, "");

export function topology(items: Item[], problems: Problem[] = []): Topology {
  const of = (kind: Item["kind"], name: string) => problems.filter((p) => p.kind === kind && p.name === name);
  const clusters = new Map(items.filter((i) => i.kind === "cluster").map((c) => [c.name, c]));
  const ways: Way[] = [];
  const passing = new Map<string, number>();
  const hosts = new Map<string, number>();
  const groups: Topology["groups"] = new Map();

  const routes = items
    .filter((i) => i.kind === "route")
    .map((item): Extract<Place, { kind: "route" }> => {
      const named = strs(item.spec, "match.hosts");
      const split = objs(item.spec, "split").map((x) => ({ cluster: String(x.cluster ?? ""), weight: Number(x.weight ?? 0) }));
      const one = str(item.spec, "cluster");
      const canary = objs(item.spec, "canary").map((x) => String(x.cluster ?? ""));
      const host = named[0] ?? anyHost;
      const to = [...new Set([...split.map((x) => x.cluster), ...(one && !split.length ? [one] : []), ...canary])].filter(Boolean);
      const group = [host, to.join("+"), parent(pathOf(item.spec))].join(" ");
      return { id: `route:${item.name}`, kind: "route", item, problems: of("route", item.name), host, clusters: to, group };
    })
    .sort((a, b) => Number(a.host === anyHost) - Number(b.host === anyHost) || a.host.localeCompare(b.host) || a.clusters.join().localeCompare(b.clusters.join()) || pathOf(a.item.spec).localeCompare(pathOf(b.item.spec)) || a.item.name.localeCompare(b.item.name));

  for (const r of routes) {
    const s = r.item.spec;
    const removed = r.item.change === "removed" || undefined;
    const g = groups.get(r.group);
    groups.set(r.group, { path: parent(pathOf(s)), count: (g?.count ?? 0) + 1 });
    const named = strs(s, "match.hosts");
    for (const h of named.length ? named : [anyHost]) {
      hosts.set(h, (hosts.get(h) ?? 0) + (removed ? 0 : 1));
      ways.push({ from: `host:${h}`, to: r.id, value: 1, removed });
    }
    const split = objs(s, "split");
    const all = split.reduce((n, x) => n + Number(x.weight ?? 0), 0);
    for (const name of r.clusters) {
      const share = split.filter((x) => x.cluster === name).reduce((n, x) => n + Number(x.weight ?? 0), 0);
      const value = split.length ? (all ? share / all : 0) : name === str(s, "cluster") ? 1 : 0;
      const canary = objs(s, "canary").some((x) => x.cluster === name) || undefined;
      ways.push({ from: r.id, to: `cluster:${name}`, value, ...(split.length ? { percent: Math.round(value * 100) } : {}), canary, removed, undefined: !clusters.has(name) || undefined });
      if (!removed) passing.set(name, (passing.get(name) ?? 0) + value);
    }
  }

  const places: Place[] = [...hosts].sort(([a], [b]) => Number(a === anyHost) - Number(b === anyHost) || a.localeCompare(b)).map(([host, n]) => ({ id: `host:${host}`, kind: "host", host, routes: n }));
  places.push(...routes);
  const used = new Set([...clusters.keys(), ...routes.flatMap((r) => r.clusters)]);
  for (const name of [...used].sort()) {
    const item = clusters.get(name);
    places.push({ id: `cluster:${name}`, kind: "cluster", name, item, problems: of("cluster", name), routes: routes.filter((r) => r.item.change !== "removed" && r.clusters.includes(name)).length });
    if (!item) continue;
    const removed = item.change === "removed" || undefined;
    const through = passing.get(name) ?? 0;
    if (get(item.spec, "discovery")) {
      const id = `endpoint:${name}/discovery`;
      places.push({ id, kind: "endpoint", cluster: name, address: str(item.spec, "discovery.service"), discoverer: str(item.spec, "discovery.discoverer") });
      ways.push({ from: `cluster:${name}`, to: id, value: through, removed });
      continue;
    }
    const ends = objs(item.spec, "endpoints");
    const sum = ends.reduce((n, e) => n + Number(e.weight ?? 1), 0);
    for (const e of ends) {
      const id = `endpoint:${name}/${e.address}`;
      places.push({ id, kind: "endpoint", cluster: name, address: String(e.address), ...(e.zone ? { zone: String(e.zone) } : {}), ...(e.weight ? { weight: Number(e.weight) } : {}) });
      ways.push({ from: `cluster:${name}`, to: id, value: (through * Number(e.weight ?? 1)) / sum, removed });
    }
  }
  return { places, ways, groups };
}
