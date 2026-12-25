import { createHash } from "node:crypto";
import type { ServerResponse } from "node:http";

import { stringify } from "smol-toml";
import type { Connect, Plugin } from "vite";

import type { AuditEntry, Change, Changed, Draft, GatewayNode, Item, Kind, NodeState, Overview, Problem, Revision, Spec } from "../src/lib/api.ts";

// mock answers as quay's control plane does, with made-up data, for looking at
// the console without one. The draft is kept while the server runs, so that a
// route may be made, published and rolled back. The cookie "look" shows the
// console's other states: empty, error, slow, broken (a draft with problems)
// viewer or denied.

const ago = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString();
const site = "harbor.example.com";

interface Resource {
  kind: Kind;
  name: string;
  spec: Spec;
}

const auth = (...providers: string[]) => ({ auth: { providers } });
const open = { auth: { public: true } };
const route = (name: string, host: string, match: Spec, cluster: string, plugins: Spec, more: Spec = {}): Resource => ({ kind: "route", name, spec: { name, match: { hosts: [`${host}.${site}`], ...match }, cluster, plugins, ...more } });
const verb = (name: string, more: Spec = {}) => route(`ward-me-${name}`, "ward", { path: `/v1/me:${name}`, methods: ["POST"] }, "ward", { ...auth("ward"), rate_limit: { per_subject: { rate: 5, burst: 10 } } }, more);

// published is revision 6: 22 routes to 5 clusters, as many as one small
// installation has.
const published: Resource[] = [
  { kind: "provider", name: "ward", spec: { name: "ward", ward: { issuer: `https://auth.${site}`, apps: ["console", "mobile"] } } },
  { kind: "provider", name: "service-keys", spec: { name: "service-keys", api_key: { prefix: "hbr", bearer: true, store: { url: `https://auth.${site}/v1/keys/{id}`, token: "${KEY_STORE_TOKEN}" }, cache_ttl: "30s" } } },
  { kind: "cluster", name: "ward", spec: { name: "ward", protocol: "http1", endpoints: [{ address: "10.20.0.11:8081", zone: "a" }, { address: "10.20.0.12:8081", zone: "b" }], health_check: { type: "http", path: "/healthz", interval: "5s" }, load_balancing: { policy: "least_request" } } },
  { kind: "cluster", name: "weir", spec: { name: "weir", protocol: "http1", endpoints: [{ address: "10.20.0.21:8082" }, { address: "10.20.0.22:8082" }, { address: "10.20.0.23:8082" }], health_check: { type: "http", path: "/healthz", interval: "5s" } } },
  { kind: "cluster", name: "quay-control", spec: { name: "quay-control", protocol: "http1", endpoints: [{ address: "10.20.0.31:9902" }], health_check: { type: "http", path: "/healthz" } } },
  { kind: "cluster", name: "consoles", spec: { name: "consoles", protocol: "http1", endpoints: [{ address: "10.20.0.41:8080" }, { address: "10.20.0.42:8080" }] } },
  { kind: "cluster", name: "mast", spec: { name: "mast", protocol: "h2c", discovery: { discoverer: "consul", service: "mast" }, health_check: { type: "grpc", interval: "10s" } } },
  route("auth-pages", "auth", { prefix: "/" }, "ward", { ...open, rate_limit: { per_ip: { rate: 20, burst: 60 } } }),
  route("auth-keys", "auth", { path: "/.well-known/jwks.json", methods: ["GET"] }, "ward", { ...open, cache: { ttl: "5m" } }),
  route("auth-token", "auth", { path: "/oauth2/token", methods: ["POST"] }, "ward", { ...open, rate_limit: { per_ip: { rate: 5, burst: 20 } } }),
  route("ward-console", "ward", { prefix: "/", methods: ["GET", "HEAD"] }, "consoles", open),
  route("ward-api", "ward", { prefix: "/v1" }, "ward", auth("ward", "service-keys")),
  verb("changePassword"),
  verb("setUpFactor"),
  verb("confirmFactor"),
  verb("removeFactor"),
  verb("addPasskey"),
  verb("signOutElsewhere"),
  verb("deleteAccount", { timeout: "30s" }),
  route("weir-console", "weir", { prefix: "/", methods: ["GET", "HEAD"] }, "consoles", open),
  route("weir-admin", "weir", { prefix: "/weir/v1/admin" }, "weir", { ...auth("ward"), rate_limit: { per_ip: { rate: 20, burst: 100 } } }),
  route("weir-models", "weir", { prefix: "/v1" }, "weir", { ...auth("service-keys"), rate_limit: { per_subject: { rate: 50, burst: 100 } }, max_concurrency: 400 }, { stream_timeout: "15m", idle_timeout: "2m" }),
  route("weir-messages", "weir", { path: "/v1/messages", methods: ["POST"] }, "weir", { ...auth("service-keys"), circuit_breaker: { failures: 5, cooldown: "15s" } }, { stream_timeout: "15m" }),
  route("quay-console", "quay", { prefix: "/", methods: ["GET", "HEAD"] }, "consoles", open),
  route("quay-api", "quay", { prefix: "/v1" }, "quay-control", { ...auth("ward"), rate_limit: { per_ip: { rate: 20, burst: 100 } } }),
  route("mast-console", "mast", { prefix: "/", methods: ["GET", "HEAD"] }, "consoles", open),
  route("mast-api", "mast", { prefix: "/v1" }, "mast", { ...auth("ward"), cors: { allowed_origins: [`https://mast.${site}`] } }, { transcode: { services: ["mast.v1.Settings"] } }),
  route("mast-watch", "mast", { path: "/v1/watch", methods: ["GET"] }, "mast", auth("service-keys"), { stream_timeout: "1h" }),
  route("mast-events", "mast", { path: "/v1/events", methods: ["POST"] }, "mast", auth("service-keys")),
];

// The draft moves a tenth of the models' traffic to a new version, lets the
// token endpoint take more and drops a route.
const changed = (): Resource[] => [
  ...published
    .filter((r) => r.name !== "mast-events")
    .map((r) => {
      if (r.name === "weir-models") {
        return { ...r, spec: { ...r.spec, cluster: undefined, split: [{ cluster: "weir", weight: 90 }, { cluster: "weir-next", weight: 10 }], canary: [{ cluster: "weir-next", when: { orgs: ["org-harbor"] } }] } };
      }
      if (r.name === "auth-token") return { ...r, spec: { ...r.spec, plugins: { ...open, rate_limit: { per_ip: { rate: 10, burst: 40 } } } } };
      return r;
    }),
  { kind: "cluster", name: "weir-next", spec: { name: "weir-next", protocol: "http1", endpoints: [{ address: "10.20.0.24:8082" }], health_check: { type: "http", path: "/healthz", interval: "5s" } } },
];

const messages = ["Put the consoles behind one address each", "Route ward's account pages by verb", "Limit sign-in by client address", "Serve weir's console at weir.harbor.example.com", "Give model streams fifteen minutes", "Watch flags over HTTP"];
const authors = ["lin.xia", "tomas", "lin.xia", "key:ci", "aki", "lin.xia"];
const taken = [[0, 9], [0, 17], [0, 18], [0, 21], [0, 27], [0, published.length]];
interface Kept extends Revision {
  resources: Resource[];
}
let revisions: Kept[] = [];
let draft = new Map<string, Item>();
let edits = 0;
const id = (r: { kind: Kind; name: string }) => `${r.kind}/${r.name}`;
const sha = (s: string) => createHash("sha256").update(s).digest("hex");
const plural = { provider: "auth.providers", cluster: "clusters", route: "routes" } as const;
const toDocument = (rs: Resource[]) => (["provider", "cluster", "route"] as const).flatMap((k) => rs.filter((r) => r.kind === k).sort((a, b) => a.name.localeCompare(b.name)).map((r) => `[[${plural[k]}]]\n${stringify(r.spec)}`)).join("\n");
const revision = (number: number, message: string, author: string, resources: Resource[], at: string, restored_from?: number): Kept => ({ number, message, author, resources, document: toDocument(resources), sha256: sha(toDocument(resources)), created_at: at, ...(restored_from ? { restored_from } : {}) });
const toDraft = (rs: Resource[], by: string, hours: number) => new Map(rs.map((r): [string, Item] => [id(r), { ...r, version: ++edits, updated_by: by, updated_at: ago(hours) }]));

function reset() {
  revisions = messages.map((m, i) => revision(i + 1, m, authors[i], published.slice(...taken[i]), ago([620, 411, 388, 190, 74, 27][i])));
  draft = toDraft(changed(), "lin.xia", 27);
  for (const n of ["route/weir-models", "route/auth-token", "cluster/weir-next"]) Object.assign(draft.get(n)!, { updated_by: "aki", updated_at: ago(1.4) });
}
reset();

const active = () => revisions.at(-1)!;
const stable = (v: unknown): string => JSON.stringify(v, (_, x) => (x && typeof x === "object" && !Array.isArray(x) ? Object.fromEntries(Object.entries(x).sort(([a], [b]) => a.localeCompare(b))) : x));
function changes(from: Resource[], to: Resource[]): Changed[] {
  const was = new Map(from.map((r) => [id(r), r]));
  const is = new Map(to.map((r) => [id(r), r]));
  const of = (r: Resource, change: Change): Changed => ({ kind: r.kind, name: r.name, change });
  return [...to.flatMap((r) => (!was.has(id(r)) ? [of(r, "added")] : stable(was.get(id(r))!.spec) !== stable(r.spec) ? [of(r, "modified")] : [])), ...from.filter((r) => !is.has(id(r))).map((r) => of(r, "removed"))];
}

// diff is a unified diff by the longest common subsequence.
function diff(a: string, b: string, from: string, to: string): string {
  const [x, y] = [a.split("\n"), b.split("\n")];
  const best = Array.from({ length: x.length + 1 }, () => new Uint16Array(y.length + 1));
  for (let i = x.length - 1; i >= 0; i--) for (let j = y.length - 1; j >= 0; j--) best[i][j] = x[i] === y[j] ? best[i + 1][j + 1] + 1 : Math.max(best[i + 1][j], best[i][j + 1]);
  const all: { sign: string; text: string; i: number; j: number }[] = [];
  for (let i = 0, j = 0; i < x.length || j < y.length; ) {
    if (i < x.length && j < y.length && x[i] === y[j]) all.push({ sign: " ", text: x[i], i: i++, j: j++ });
    else if (i < x.length && (j >= y.length || best[i + 1][j] >= best[i][j + 1])) all.push({ sign: "-", text: x[i], i: i++, j });
    else all.push({ sign: "+", text: y[j], i, j: j++ });
  }
  const near = all.map((_, k) => all.slice(Math.max(0, k - 3), k + 4).some((l) => l.sign !== " "));
  const out = [`--- ${from}`, `+++ ${to}`];
  for (let k = 0; k < all.length; k++) {
    if (!near[k]) continue;
    let end = k;
    while (end < all.length && near[end]) end++;
    const hunk = all.slice(k, end);
    out.push(`@@ -${hunk[0].i + 1},${hunk.filter((l) => l.sign !== "+").length} +${hunk[0].j + 1},${hunk.filter((l) => l.sign !== "-").length} @@`, ...hunk.map((l) => l.sign + l.text));
    k = end;
  }
  return out.length > 2 ? out.join("\n") + "\n" : "";
}

// problems is a little of what the control plane checks.
function problems(rs: Resource[]): Problem[] {
  const has = (kind: Kind, name: unknown) => rs.some((r) => r.kind === kind && r.name === name);
  return rs.flatMap((r): Problem[] => {
    if (r.kind !== "route") return [];
    const s = r.spec as { cluster?: string; split?: { cluster: string }[]; plugins?: { auth?: { public?: boolean; providers?: string[] } } };
    const to = s.split?.map((x) => x.cluster) ?? (s.cluster ? [s.cluster] : []);
    const a = s.plugins?.auth;
    return [
      ...(to.length ? [] : [{ kind: r.kind, name: r.name, field: "cluster", message: "set cluster or split" }]),
      ...to.filter((c) => !has("cluster", c)).map((c) => ({ kind: r.kind, name: r.name, field: s.split ? "split" : "cluster", message: `cluster "${c}" is not defined` })),
      ...(a?.public || a?.providers?.length ? [] : [{ kind: r.kind, name: r.name, field: "plugins.auth", message: "say who may call: set public or providers" }]),
    ];
  });
}

const node = (name: string, state: NodeState, more: Partial<GatewayNode> = {}): GatewayNode => ({ name, state, address: "10.20.0.2:443", quay_version: "v0.17.0", revision: active().number, started_at: ago(200), seen_at: ago(0.003), ...more });
const nodes = () => [node("edge-1", "current"), node("edge-2", "current", { address: "10.20.0.3:443" }), node("edge-3", "behind", { address: "10.20.1.2:443", revision: active().number - 1, seen_at: ago(0.02) })];
const audit = (): AuditEntry[] => [
  { id: 42, at: ago(0.6), actor: "key:ci", action: "update", kind: "client_policy", name: "apps" },
  { id: 41, at: ago(1.4), actor: "aki", action: "update", kind: "route", name: "weir-models" },
  { id: 40, at: ago(1.5), actor: "aki", action: "create", kind: "cluster", name: "weir-next" },
  { id: 39, at: ago(27), actor: "lin.xia", action: "publish", revision: 6, detail: { message: "Limit weir-messages per key" } },
  { id: 38, at: ago(28), actor: "lin.xia", action: "update", kind: "route", name: "weir-messages" },
  { id: 37, at: ago(75), actor: "lin.xia", action: "forget_node", name: "edge-0" },
  { id: 36, at: ago(76), actor: "key:ci", action: "import", detail: { resources: 29 } },
  { id: 35, at: ago(200), actor: "aki", action: "delete", kind: "route", name: "weir-legacy" },
];
const audited = (q: URLSearchParams) =>
  audit().filter((e) => (["actor", "action", "kind", "name"] as const).every((k) => !q.get(k) || e[k] === q.get(k)) && (!q.get("from") || e.at >= q.get("from")!) && (!q.get("to") || e.at < q.get("to")!));

const text = (status: number, body: string) => ({ status, text: body });
const fail = (status: number, reason: string, detail: string, metadata: Record<string, string> = {}, more: object[] = []) => ({
  status,
  json: { title: String(status), status, detail, details: [{ "@type": "type.googleapis.com/google.rpc.ErrorInfo", reason, domain: "quay.luminyra.dev", metadata }, ...more] },
});

function answer(method: string, url: URL, body: string, state: string): { status?: number; json?: unknown; text?: string } | undefined {
  const p = decodeURIComponent(url.pathname);
  const q = url.searchParams;
  const now = [...draft.values()];
  const empty = state === "empty";
  const broken = state === "broken" ? now.filter((r) => r.name !== "weir-next") : now;
  const list = empty ? [] : broken;
  const was = empty ? [] : active().resources;
  const theDraft = (): Draft => {
    const doc = toDocument(list);
    return { base: empty ? 0 : active().number, sha256: sha(doc), changes: changes(was, list), diff: empty ? "" : diff(active().document!, doc, `revision ${active().number}`, "draft"), problems: problems(list) };
  };
  const plain = ({ resources: _r, document: _d, ...r }: Kept): Revision => r;
  if (p === "/v1/login") return { json: { ward: null } };
  if (p === "/v1/me") return { json: { subject: "u-lin", name: "林夏", role: state === "viewer" ? "viewer" : "publisher", via: "ward" } };
  if (p === "/v1/overview") {
    const count = (k: Kind) => list.filter((r) => r.kind === k).length;
    const ns = empty ? [] : nodes();
    return { json: { active: empty ? null : plain(active()), draft: { changes: changes(was, list).length }, resources: { providers: count("provider"), clusters: count("cluster"), routes: count("route") }, nodes: { total: ns.length, states: Object.fromEntries((["current", "behind", "failing", "offline"] as const).map((s) => [s, ns.filter((n) => n.state === s).length])) as Overview["nodes"]["states"] }, consul: null } satisfies Overview };
  }
  if (p === "/v1/resources") {
    const change = new Map(changes(was, list).map((c) => [id(c), c.change]));
    const items = [...list.map((r): Item => ({ ...r, change: change.get(id(r)) })), ...was.filter((r) => change.get(id(r)) === "removed").map((r): Item => ({ ...r, version: 0, change: "removed" }))];
    return { json: { items: items.filter((r) => !q.get("kind") || r.kind === q.get("kind")).sort((a, b) => a.name.localeCompare(b.name)) } };
  }
  const [, kind, name] = /^\/v1\/resources\/(\w+)\/(.+)$/.exec(p) ?? [];
  if (kind) {
    const key = `${kind}/${name}`;
    const at = draft.get(key);
    if (method === "PUT") {
      const { spec, version } = JSON.parse(body) as { spec: Spec; version: number };
      if (version !== (at?.version ?? 0)) return at ? fail(409, version ? "RESOURCE_STALE" : "RESOURCE_EXISTS", `${kind} ${name}: in the way`, { kind, name: name! }) : fail(404, "RESOURCE_NOT_FOUND", `${kind} ${name}: not found`, { kind, name: name! });
      const next: Item = { kind: kind as Kind, name, spec, version: ++edits, updated_by: "lin.xia", updated_at: ago(0) };
      const wrong = problems([...now.filter((r) => id(r) !== key), next]).filter((x) => x.name === name);
      if (wrong.length) return fail(422, "CONFIGURATION_REJECTED", "the configuration is rejected", {}, [{ "@type": "quay.luminyra.dev/ConfigurationProblems", problems: wrong }]);
      draft.set(key, next);
      return { json: next };
    }
    if (!at) return fail(404, "RESOURCE_NOT_FOUND", `${kind} ${name}: not found`, { kind, name: name! });
    if (method === "DELETE") return draft.delete(key), { status: 204, text: "" };
    return { json: at };
  }
  if (p === "/v1/draft") return { json: theDraft() };
  if (p === "/v1/draft/discard") return (draft = toDraft(active().resources, "lin.xia", 0)), { json: theDraft() };
  if (p === "/v1/export") return text(200, toDocument(list));
  if (p === "/v1/nodes") return { json: { items: empty ? [] : nodes(), active: empty ? 0 : active().number } };
  if (p === "/v1/audit") return { json: { items: empty ? [] : audited(q), next: null } };
  if (p === "/v1/revisions" && method === "POST") {
    const rs = now.map(({ kind, name, spec }) => ({ kind, name, spec }));
    revisions.push(revision(active().number + 1, (JSON.parse(body) as { message: string }).message, "lin.xia", rs, ago(0)));
    return { json: plain(active()) };
  }
  if (p === "/v1/revisions") return { json: { items: empty ? [] : [...revisions].reverse().slice(0, Number(q.get("limit") ?? 50)).map(plain), next: null, active: empty ? 0 : active().number } };
  const [, n, rest] = /^\/v1\/revisions\/(\d+)(?:\/(\w+))?$/.exec(p) ?? [];
  const rev = revisions.find((r) => r.number === Number(n));
  if (!rev) return undefined;
  if (rest === "diff") {
    const against = revisions.find((r) => r.number === (Number(q.get("against")) || rev.number - 1));
    return { json: { revision: rev.number, against: against?.number ?? 0, changes: changes(against?.resources ?? [], rev.resources), diff: diff(against?.document ?? "", rev.document!, `revision ${against?.number ?? 0}`, `revision ${rev.number}`) } };
  }
  if (rest === "rollback") {
    const { message, force } = JSON.parse(body) as { message: string; force: boolean };
    if (!force && changes(active().resources, now).length) return fail(409, "UNPUBLISHED_CHANGES", "the draft has unpublished changes");
    revisions.push(revision(active().number + 1, message || `Roll back to revision ${rev.number}`, "lin.xia", rev.resources, ago(0), rev.number));
    draft = toDraft(rev.resources, "lin.xia", 0);
    return { json: plain(active()) };
  }
  return { json: rev };
}

const send = (res: ServerResponse, status: number, type: string, body: string) => {
  res.statusCode = status;
  res.setHeader("Content-Type", type);
  res.end(status === 204 ? undefined : body);
};
const json = (res: ServerResponse, v: unknown, status = 200) => send(res, status, "application/json", JSON.stringify(v));

// api is the control plane's API alone. A state other than the usual is in the
// address, as /look-error/v1/draft. bridge's preview has it too.
export const api: Connect.NextHandleFunction = (req, res, next) => {
  const url = new URL(req.url ?? "/", "http://look");
  const [, state = "", path] = /^(?:\/look-(\w+))?(\/v1\/.*)$/.exec(url.pathname) ?? [];
  if (!path) return next();
  url.pathname = path;
  if (state === "denied" && path !== "/v1/login") return json(res, fail(403, "NO_ROLE", "you have no role in the control plane").json, 403);
  const known = path === "/v1/login" || path === "/v1/me";
  if (state === "slow" && !known) return;
  if (state === "error" && !known) return json(res, { title: "Internal Server Error", status: 500, detail: "Internal Server Error", code: "INTERNAL" }, 500);
  let body = "";
  req.on("data", (c: Buffer) => (body += c.toString()));
  req.on("end", () => {
    const a = answer(req.method ?? "GET", url, body, state);
    if (!a) return json(res, fail(404, "ENDPOINT_NOT_FOUND", "the API has no such endpoint").json, 404);
    if (a.text !== undefined) send(res, a.status ?? 200, "text/plain", a.text);
    else json(res, a.json, a.status);
  });
};

export function mock(): Plugin {
  const handle: Connect.NextHandleFunction = (req, res, next) => {
    const url = new URL(req.url ?? "/", `http://${req.headers.host}`);
    // The API's requests carry no cookies: the state goes in their address.
    const picked = /(?:^|; )look=(\w+)/.exec(req.headers.cookie ?? "")?.[1];
    if (url.pathname === "/config.json") return json(res, { server: picked ? `/look-${picked}/` : "/" });
    if (url.pathname === "/look/reset") return reset(), json(res, {});
    api(req, res, next);
  };
  return {
    name: "quay-mock",
    configureServer: (server) => void server.middlewares.use(handle),
    configurePreviewServer: (server) => void server.middlewares.use(handle),
  };
}
