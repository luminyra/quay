import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

import { inWords, readAnswer, type Words } from "./errors.ts";

// words is one of the console's catalogs, read as i18next would.
function words(lang: string): Words {
  const catalog = JSON.parse(readFileSync(new URL(`../locales/${lang}.json`, import.meta.url), "utf8"));
  const find = (key: string): unknown => key.split(".").reduce<unknown>((at, k) => (at as Record<string, unknown> | undefined)?.[k], catalog);
  return { has: (key) => typeof find(key) === "string", say: (key, values) => String(find(key)).replace(/\{\{(\w+)\}\}/g, (_, k: string) => values[k] ?? "") };
}

const body = (reason: string, metadata: Record<string, string> = {}, domain = "quay.luminyra.dev", more: object[] = []) =>
  JSON.stringify({ status: 409, detail: "as it was put", code: "ABORTED", details: [...more, { "@type": "type.googleapis.com/google.rpc.ErrorInfo", reason, domain, metadata }] });

test("a reason is put into the console's language, with the roles and kinds in it", () => {
  const role = readAnswer(body("ROLE_REQUIRED", { required: "publisher", role: "editor" }));
  assert.equal(role.reason, "ROLE_REQUIRED");
  assert.equal(inWords(role, "", words("zh")), "这个操作需要发布者角色，即 ward 中 quay 为此配置的角色，例如 quay.publisher。");
  assert.match(inWords(role, "", words("en")), /^This needs the role Publisher: .* such as quay\.publisher\.$/);
  const stale = readAnswer(body("RESOURCE_STALE", { kind: "route", name: "orders" }));
  assert.match(inWords(stale, "", words("zh")), /^路由 orders /);
  // The console has no name for this kind.
  assert.match(inWords(readAnswer(body("RESOURCE_EXISTS", { kind: "tunnel", name: "apps" })), "", words("zh")), /tunnel apps/);
});

test("a reason without words, or of somebody else's, is shown as it was put", () => {
  assert.equal(inWords(readAnswer(body("NEW_REASON")), "", words("zh")), "as it was put");
  const other = readAnswer(body("DRAFT_CHANGED", {}, "example.com"));
  assert.equal(other.reason, undefined);
  assert.equal(inWords(other, "", words("zh")), "as it was put");
});

test("a failure of the control plane's own has words too", () => {
  const answer = readAnswer(JSON.stringify({ title: "Internal Server Error", status: 500, detail: "internal error", code: "INTERNAL" }));
  assert.equal(inWords(answer, "", words("zh")), "控制平面出错了，原因在它的日志里。");
});

test("a rejected configuration brings its problems", () => {
  const problems = [{ kind: "route", name: "a", field: "cluster", message: "is unknown" }];
  const answer = readAnswer(body("CONFIGURATION_REJECTED", {}, undefined, [{ "@type": "quay.luminyra.dev/ConfigurationProblems", problems }]));
  assert.deepEqual(answer.problems, problems);
});

test("what is no problem falls back to the status", () => {
  for (const text of ["", "null", "7", "<html>bad gateway</html>", '{"error":"old"}', '{"details":[null,3]}']) {
    assert.equal(inWords(readAnswer(text), "Bad Gateway", words("en")), "Bad Gateway", text);
  }
});
