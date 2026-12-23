import type { Item } from "./api.ts";
import { get, objs, str, strs } from "./spec.ts";

// Which route takes a request, worked out as the gateway does (lane's router):
// the highest priority first; then an exact host before a wildcard, the longer
// first, before any host; then the path segment by segment, where a literal
// beats a parameter and going on beats ending in a prefix, and an exact path
// beats a prefix that ends with it; then a route that names methods, then the
// one with more headers, then the one listed first.

export interface Asked {
  method: string;
  host: string;
  path: string;
}

// readAddress reads "POST https://api.example.com/v1/orders?x=1", with or
// without the method and the scheme. What has no host and path is no address.
export function readAddress(text: string): Asked | undefined {
  const m = /^(?:([a-z]+)\s+)?(?:https?:\/\/)?([^\s/?#:]+\.[^\s/?#:]+|localhost)(?::\d+)?(\/[^\s?#]*)(?:[?#]\S*)?$/i.exec(text.trim());
  return m ? { method: (m[1] ?? "GET").toUpperCase(), host: m[2].toLowerCase().replace(/\.$/, ""), path: m[3] } : undefined;
}

// pathOf is a route's pattern as it is shown: /v1/* or /v1/me.
export function pathOf(spec: Item["spec"]): string {
  const exact = str(spec, "match.path");
  if (exact) return exact;
  return `${str(spec, "match.prefix").replace(/\/+$/, "")}/*`;
}

function hostRank(hosts: string[], host: string): number {
  if (hosts.length === 0) return 0;
  return Math.max(
    -1,
    ...hosts.map((h) => {
      const x = h.toLowerCase().replace(/\.$/, "");
      if (x === host) return Infinity;
      return x.startsWith("*") && host.length > x.length - 1 && host.endsWith(x.slice(1)) ? x.length : -1;
    }),
  );
}

// pathRank is how a pattern matches a path, a figure for each segment: 3 a
// literal, 2 a parameter, 1 the end of the pattern where the path goes on.
function pathRank(spec: Item["spec"], path: string): number[] | undefined {
  const exact = str(spec, "match.path");
  const pattern = exact || str(spec, "match.prefix").replace(/\/+$/, "");
  const want = pattern ? pattern.slice(1).split("/") : [];
  const have = path.slice(1).split("/");
  if (want.length > have.length) return undefined;
  const rank: number[] = [];
  for (const [i, w] of want.entries()) {
    if (w === have[i]) rank.push(3);
    else if (w.length > 1 && w.startsWith("{") && have[i] !== "") rank.push(2);
    else return undefined;
  }
  if (want.length < have.length) return exact ? undefined : [...rank, 1];
  return [...rank, exact ? 1 : 0];
}

function compare(a: number[], b: number[]): number {
  for (let i = 0; i < Math.max(a.length, b.length); i++) if ((a[i] ?? 0) !== (b[i] ?? 0)) return (b[i] ?? 0) - (a[i] ?? 0);
  return 0;
}

export interface Answer {
  route?: Item;
  // methods are those the address is served by, when not by the one asked for.
  methods: string[];
  // conditional are routes that would come first if the request carried the
  // headers they ask for, which an address does not say.
  conditional: Item[];
}

export function resolve(asked: Asked, routes: Item[]): Answer {
  const at = routes
    .map((route, i) => ({ route, i, host: hostRank(strs(route.spec, "match.hosts"), asked.host), path: pathRank(route.spec, asked.path), headers: objs(route.spec, "match.headers").length, methods: strs(route.spec, "match.methods"), priority: Number(get(route.spec, "priority") ?? 0) }))
    .filter((r) => r.host >= 0 && r.path && r.route.change !== "removed" && get(r.route.spec, "internal") !== true)
    .sort((a, b) => b.priority - a.priority || (a.host === b.host ? 0 : b.host - a.host) || compare(a.path!, b.path!) || Math.min(b.methods.length, 1) - Math.min(a.methods.length, 1) || b.headers - a.headers || a.i - b.i);
  const fits = at.filter((r) => r.methods.length === 0 || r.methods.includes(asked.method));
  const first = fits.findIndex((r) => r.headers === 0);
  return {
    route: fits[first]?.route,
    methods: first < 0 ? [...new Set(at.flatMap((r) => r.methods))] : [],
    conditional: (first < 0 ? fits : fits.slice(0, first)).map((r) => r.route),
  };
}
