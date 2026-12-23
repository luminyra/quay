import type { Change, Changed, Item, Kind, Spec } from "./api.ts";
import { isObj, type Obj, objs, str, strs } from "./spec.ts";
import { anyHost, type Place, topology, type Way } from "./topology.ts";

// What becomes of a configuration between two of its versions: field by field,
// and as the ways its requests take.

export interface Named {
  kind: Kind;
  name: string;
  spec: Spec;
}

export interface FieldChange {
  path: string;
  before?: unknown;
  after?: unknown;
}

const same = (a: unknown, b: unknown): boolean => {
  if (Array.isArray(a) && Array.isArray(b)) return a.length === b.length && a.every((x, i) => same(x, b[i]));
  if (isObj(a) && isObj(b)) return [...new Set([...Object.keys(a), ...Object.keys(b)])].every((k) => same(a[k], b[k]));
  return a === b;
};

// fields are the settings in which two specs differ, by their path. A list is
// one setting, and so is a table that only one of them has.
export function fields(before: Obj, after: Obj, at = ""): FieldChange[] {
  return [...new Set([...Object.keys(before), ...Object.keys(after)])].flatMap((k) => {
    const [a, b] = [before[k], after[k]];
    if (same(a, b)) return [];
    const path = at ? `${at}.${k}` : k;
    return isObj(a) && isObj(b) ? fields(a, b, path) : [{ path, before: a, after: b }];
  });
}

// written is a setting's value in a line.
export function written(v: unknown): string {
  if (Array.isArray(v)) return v.map((x) => (isObj(x) && x.cluster !== undefined && x.weight !== undefined && Object.keys(x).length === 2 ? `${x.cluster} ${x.weight}` : written(x))).join(", ");
  if (isObj(v)) {
    const entries = Object.entries(v).filter(([, x]) => x !== undefined);
    return entries.length === 1 && entries[0][0] === "address" ? String(entries[0][1]) : entries.map(([k, x]) => `${k} ${written(x)}`).join(" ");
  }
  return String(v);
}

export interface ChangedPlace {
  place: Place;
  // before and after say on which side it is.
  before: boolean;
  after: boolean;
  change?: Change;
}

export interface ChangedWay {
  from: string;
  to: string;
  before?: Way;
  after?: Way;
  change?: Change;
}

export interface Difference {
  places: ChangedPlace[];
  ways: ChangedWay[];
  groups: Map<string, { path: string; count: number }>;
}

const clustersOf = (r: Named) => [str(r.spec, "cluster"), ...objs(r.spec, "split").map((x) => String(x.cluster ?? "")), ...objs(r.spec, "canary").map((x) => String(x.cluster ?? ""))].filter(Boolean);

const hostsOf = (r: Named) => {
  const named = strs(r.spec, "match.hosts");
  return named.length ? named : [anyHost];
};

// share is how much of a route goes a way, of 100.
export const share = (w: Way): number => w.percent ?? Math.round(w.value * 100);

// difference is the part of two configurations that changes touch: the routes
// they change and those that lead to a cluster or ask a provider they change,
// with where these lead before and after.
export function difference(was: Named[], is: Named[], changes: Changed[]): Difference {
  const touched = new Map(changes.map((c) => [`${c.kind}/${c.name}`, c.change]));
  const has = (kind: Kind, name: string) => touched.has(`${kind}/${name}`);
  const concerned = new Set([...was, ...is].filter((r) => r.kind === "route" && (has("route", r.name) || clustersOf(r).some((c) => has("cluster", c)) || strs(r.spec, "plugins.auth.providers").some((p) => has("provider", p)))).map((r) => r.name));
  const used = new Set([...was, ...is].filter((r) => r.kind === "route" && concerned.has(r.name)).flatMap(clustersOf));
  const part = (rs: Named[]) => topology(rs.filter((r) => (r.kind === "route" ? concerned.has(r.name) : r.kind === "cluster" && (used.has(r.name) || has("cluster", r.name)))).map((r): Item => ({ kind: r.kind, name: r.name, spec: r.spec, version: 0 })));
  const [a, b] = [part(was), part(is)];

  // Hosts and clusters come and go with the whole, not with this part of it.
  const all = (rs: Named[]) => new Set(rs.flatMap((r) => (r.kind === "route" ? hostsOf(r).map((h) => `host:${h}`) : r.kind === "cluster" ? [`cluster:${r.name}`] : [])));
  const [allOld, allNow] = [all(was), all(is)];
  const old = new Set(a.places.map((p) => p.id));
  const now = new Set(b.places.map((p) => p.id));
  const changeOf = (p: Place): Change | undefined => {
    if (!old.has(p.id) && !allOld.has(p.id)) return "added";
    if (!now.has(p.id) && !allNow.has(p.id)) return "removed";
    return p.kind === "route" ? touched.get(`route/${p.item.name}`) : p.kind === "cluster" ? touched.get(`cluster/${p.name}`) : undefined;
  };
  const places = [...b.places, ...a.places.filter((p) => !now.has(p.id))].map((place): ChangedPlace => ({ place, before: old.has(place.id), after: now.has(place.id), change: changeOf(place) }));

  const ways = new Map<string, ChangedWay>();
  for (const [side, t] of [["before", a], ["after", b]] as const) {
    for (const w of t.ways) {
      const key = `${w.from} ${w.to}`;
      ways.set(key, { ...ways.get(key), from: w.from, to: w.to, [side]: w });
    }
  }
  for (const w of ways.values()) {
    if (!w.before) w.change = "added";
    else if (!w.after) w.change = "removed";
    else if (w.from.startsWith("route:") && (share(w.before) !== share(w.after) || w.before.canary !== w.after.canary)) w.change = "modified";
  }
  return { places, ways: [...ways.values()], groups: new Map([...a.groups, ...b.groups]) };
}
