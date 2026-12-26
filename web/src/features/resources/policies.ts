import { useTranslation } from "react-i18next";

import { get, isObj, type Obj, str, strs } from "@/lib/spec";

const scopes = [
  ["global", "global"],
  ["per_ip", "perIP"],
  ["per_subject", "perSubject"],
] as const;

// useLimits writes a route's rate limits in a line, or nothing without any.
export function useLimits(): (spec: Obj) => string {
  const { t } = useTranslation();
  return (spec) =>
    scopes
      .filter(([key]) => get(spec, `plugins.rate_limit.${key}`))
      .map(([key, label]) => t("graph.limit", { who: t(`routes.${label}`), rate: str(spec, `plugins.rate_limit.${key}.rate`), per: str(spec, `plugins.rate_limit.${key}.per`) || "1s" }))
      .join(t("graph.and"));
}

export interface Policy {
  key: string;
  label: string;
  value: string;
}

// useMorePolicies lists what else quay does with a route's requests, past who
// may call and how often: each by its name and its main setting.
export function useMorePolicies(): (spec: Obj) => Policy[] {
  const { t } = useTranslation();
  return (spec) => {
    const on = t("graph.on");
    const plugins = get(spec, "plugins");
    const known: [path: string, label: string, value: string][] = [
      ["plugins.max_concurrency", t("graph.concurrency"), str(spec, "plugins.max_concurrency")],
      ["plugins.max_concurrency_per_subject", t("graph.subjectConcurrency"), str(spec, "plugins.max_concurrency_per_subject")],
      ["plugins.circuit_breaker", t("graph.breaker"), str(spec, "plugins.circuit_breaker.cooldown") || on],
      ["plugins.cache", t("graph.cache"), str(spec, "plugins.cache.ttl") || on],
      ["plugins.cors", "CORS", strs(spec, "plugins.cors.allowed_origins").join(", ") || on],
      ["transcode", t("graph.transcode"), strs(spec, "transcode.services").join(", ") || on],
      ["rewrite", t("graph.rewrite"), on],
      ["retry", t("graph.retry"), on],
      ["timeout", t("routes.timeout"), str(spec, "timeout")],
      ["stream_timeout", t("routes.streamTimeout"), str(spec, "stream_timeout")],
    ];
    const named = new Set(["auth", "rate_limit", ...known.map(([path]) => path.replace("plugins.", ""))]);
    return [
      ...known.filter(([path]) => get(spec, path) !== undefined).map(([key, label, value]) => ({ key, label, value })),
      // What this console has no name for goes by its own.
      ...Object.keys(isObj(plugins) ? plugins : {}).filter((k) => !named.has(k)).map((k) => ({ key: k, label: k, value: on })),
    ];
  };
}
