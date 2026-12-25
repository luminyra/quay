import type { Connection } from "@luminyra/console/embed";
import { shareLook } from "@luminyra/console/lib/look";
import { serverURL } from "@luminyra/console/lib/server";
import { SessionOver } from "@luminyra/console/lib/ward";

import { inWords, readAnswer, type Words } from "@/lib/errors";
import { i18n } from "@/lib/text";

// The console is deployed apart from the control plane. config.json,
// beside index.html, names the control plane it talks to; without it, or
// without a server in it, the console calls its own origin, as when one
// reverse proxy serves both. A server with a path, such as
// https://example.com/control/, prefixes the API's paths.
let root = new URL("/", window.location.href);

// Problem is one thing wrong with the configuration: in a resource's field,
// in a resource, or in the document as a whole.
export interface Problem {
  kind?: Kind;
  name?: string;
  field?: string;
  message: string;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly problems: Problem[] = [],
    // reason is the control plane's fixed name for what went wrong.
    readonly reason?: string,
  ) {
    super(message);
  }
}

// ask is a fetch whose failure says that no answer came. The browser's own
// words for that, such as "Failed to fetch", are English and explain nothing.
async function ask(url: URL, init: RequestInit): Promise<Response> {
  try {
    return await fetch(url, init);
  } catch (cause) {
    throw unreachable(cause);
  }
}

function unreachable(cause: unknown): ApiError {
  const e = new ApiError(0, i18n.t("errors.UNREACHABLE"), [], "UNREACHABLE");
  e.cause = cause;
  return e;
}

export interface ConsoleConfig {
  server: string;
}

// The bearer token of every request comes from the session, which may
// refresh it first; it is set once someone has signed in.
let bearer: () => Promise<string> = async () => "";
// onRejected hears of a 401, when a token stops working.
let rejected: () => void = () => {};

export function setBearer(get: () => Promise<string>, onRejected: () => void = () => {}) {
  bearer = get;
  rejected = onRejected;
}

// connect takes the place of config.json and of signing in, with ward or with a
// key, in a page that this console is embedded in.
export function connect(to: Connection) {
  root = new URL(to.server);
  setBearer(to.bearer, to.expired);
}

// settled is the configuration in force.
export const settled = (): ConsoleConfig => ({ server: root.href });

// config reads config.json and points the API at its server.
export async function config(): Promise<ConsoleConfig> {
  const res = await ask(new URL("config.json", document.baseURI), { cache: "no-store" });
  // No config.json means the console's own origin. A host that answers
  // every path with index.html, as single-page hosts and the dev server
  // do, says so with an HTML page rather than a 404.
  const json = res.headers.get("content-type")?.includes("json") ?? false;
  if (res.status === 404 || (res.ok && !json)) {
    shareLook();
    return { server: root.href };
  }
  if (!res.ok) throw new ApiError(res.status, res.statusText);
  const cfg: Partial<ConsoleConfig & { look_domain: string }> = await res.json();
  shareLook(cfg.look_domain);
  if (cfg.server) root = serverURL(cfg.server, window.location.href);
  return { server: root.href };
}

type Query = Record<string, string | number | boolean | undefined>;

function url(path: string, query?: Query): URL {
  const u = new URL(path.replace(/^\//, ""), root);
  for (const [k, v] of Object.entries(query ?? {})) {
    if (v !== undefined && v !== "") u.searchParams.set(k, String(v));
  }
  return u;
}

interface Options {
  query?: Query;
  body?: unknown;
  // raw sends the body as it is, with this content type, and reads the
  // answer as text.
  raw?: string;
  token?: string;
}

export async function request<T>(method: string, path: string, opts: Options = {}): Promise<T> {
  // A ward session that cannot be refreshed is over, as on a 401.
  const token =
    opts.token ??
    (await bearer().catch((e: unknown) => {
      const error = e instanceof SessionOver ? new ApiError(401, e.message) : e;
      if (error instanceof ApiError && error.status === 401) rejected();
      throw error;
    }));
  // The gateway in front, if there is one, answers in this language; the
  // control plane gives a reason, which the console puts into words.
  const headers: Record<string, string> = { "Accept-Language": i18n.resolvedLanguage === "zh" ? "zh-CN" : "en" };
  if (token) headers.Authorization = `Bearer ${token}`;
  if (opts.body !== undefined) headers["Content-Type"] = opts.raw ?? "application/json";
  const res = await ask(url(path, opts.query), {
    method,
    headers,
    credentials: "omit",
    body: opts.body === undefined ? undefined : opts.raw ? String(opts.body) : JSON.stringify(opts.body),
  });
  if (res.status === 204) return undefined as T;
  const text = await res.text().catch((cause: unknown) => {
    throw unreachable(cause); // the connection broke off
  });
  if (!res.ok) {
    if (res.status === 401 && opts.token === undefined) rejected();
    throw failure(res.status, text, res.statusText);
  }
  if (opts.raw !== undefined || !(res.headers.get("content-type") ?? "").includes("json")) return text as T;
  return (text ? JSON.parse(text) : undefined) as T;
}

const catalog = i18n as unknown as { exists: (key: string) => boolean; t: (key: string, values: Record<string, string>) => string };
const words: Words = { has: (key) => catalog.exists(key), say: (key, values) => catalog.t(key, values) };

function failure(status: number, text: string, fallback: string): ApiError {
  const answer = readAnswer(text);
  return new ApiError(status, inWords(answer, fallback || String(status), words), answer.problems, answer.reason);
}

export const api = {
  get: <T>(path: string, query?: Query) => request<T>("GET", path, { query }),
  text: (path: string, query?: Query) => request<string>("GET", path, { query, raw: "" }),
  post: <T>(path: string, body?: unknown) => request<T>("POST", path, { body: body ?? {} }),
  postText: <T>(path: string, body: string, type: string) => request<T>("POST", path, { body, raw: type }).then((t) => JSON.parse(String(t)) as T),
  put: <T>(path: string, body: unknown) => request<T>("PUT", path, { body }),
  del: (path: string, query?: Query) => request<void>("DELETE", path, { query }),
};

export const enc = encodeURIComponent;

// --- shapes of the control plane's API ---

export type Role = "viewer" | "editor" | "publisher";
export const roles: Role[] = ["viewer", "editor", "publisher"];

export interface Me {
  subject: string;
  name: string;
  role: Role;
  via: "ward" | "key";
}

// whoami is who signed in, and what they may do.
export const whoami = () => api.get<Me>("/v1/me");

export interface LoginInfo {
  ward: { issuer: string; client_id: string } | null;
}

export type Kind = "provider" | "cluster" | "route";
export const kinds: Kind[] = ["provider", "cluster", "route"];

export type Change = "added" | "modified" | "removed";

// Spec is a resource as quay's TOML configuration has it, keys and all.
export type Spec = Record<string, unknown>;

export interface Item {
  kind: Kind;
  name: string;
  spec: Spec;
  // version is 0 for a resource the draft removed.
  version: number;
  updated_by?: string;
  updated_at?: string;
  change?: Change;
}

export interface Changed {
  kind: Kind;
  name: string;
  change: Change;
}

export interface Draft {
  base: number;
  sha256: string;
  changes: Changed[];
  diff: string;
  problems: Problem[];
}

export interface Revision {
  number: number;
  document?: string;
  resources?: { kind: Kind; name: string; spec: Spec }[];
  sha256: string;
  message: string;
  author: string;
  restored_from?: number;
  created_at: string;
}

export interface RevisionDiff {
  revision: number;
  against: number;
  changes: Changed[];
  diff: string;
}

export type NodeState = "current" | "behind" | "failing" | "offline";
export const nodeStates: NodeState[] = ["current", "behind", "failing", "offline"];

export interface GatewayNode {
  name: string;
  address: string;
  quay_version: string;
  revision: number;
  rejected_revision?: number;
  error?: string;
  started_at?: string;
  seen_at: string;
  state: NodeState;
}

export interface Overview {
  active: Revision | null;
  draft: { changes: number };
  resources: { providers: number; clusters: number; routes: number };
  nodes: { total: number; states: Record<NodeState, number> };
  consul: { key: string; revision: number; error?: string; at?: string } | null;
}

export interface AuditEntry {
  id: number;
  at: string;
  actor: string;
  action: string;
  // kind may be one that this console has no pages for.
  kind?: Kind | "client_policy";
  name?: string;
  revision?: number;
  detail?: Record<string, unknown>;
}

// A page of a list read with before: its items and, when more follow, the
// cursor of the next page.
export interface Page<T> {
  items: T[];
  next: number | null;
}
