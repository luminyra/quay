import { ArrowRight } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { fields, written } from "@/lib/changes";
import type { Obj } from "@/lib/spec";

const scopes = { global: "global", per_ip: "perIP", per_subject: "perSubject" } as const;
const parts = { rate: "rate", burst: "burst", per: "per" } as const;

// useFieldName names a setting as the forms do, or by its path in the TOML
// where they have no field for it.
function useFieldName(): (path: string) => string | undefined {
  const { t } = useTranslation();
  const known: Record<string, string> = {
    "match.prefix": t("routes.matchValue"),
    "match.path": t("routes.matchValue"),
    "match.hosts": t("routes.hosts"),
    "match.methods": t("routes.methods"),
    cluster: t("routes.cluster"),
    split: t("routes.split"),
    canary: t("changes.canary"),
    timeout: t("routes.timeout"),
    stream_timeout: t("routes.streamTimeout"),
    "plugins.rate_limit": t("routes.rateLimits"),
    "plugins.auth.public": t("routes.public"),
    "plugins.auth.providers": t("routes.providers"),
    "plugins.auth.scopes": t("routes.scopes"),
    "plugins.cors.allowed_origins": t("routes.corsOrigins"),
    protocol: t("clusters.protocol"),
    endpoints: t("clusters.endpoints"),
    health_check: t("clusters.health"),
    "load_balancing.policy": t("clusters.balancing"),
  };
  return (path) => {
    const m = /^plugins\.rate_limit\.(global|per_ip|per_subject)(?:\.(rate|burst|per))?$/.exec(path);
    if (m) return [t("routes.rateLimits"), t(`routes.${scopes[m[1] as keyof typeof scopes]}`), m[2] && t(`routes.${parts[m[2] as keyof typeof parts]}`)].filter(Boolean).join(" ");
    return known[path];
  };
}

// FieldChanges lists the settings in which two specs differ: what each was,
// and what it becomes.
export function FieldChanges({ before, after, stacked }: { before: Obj; after: Obj; stacked?: boolean }) {
  const { t } = useTranslation();
  const name = useFieldName();
  return (
    <dl className="flex flex-col gap-2 text-sm">
      {fields(before, after).map((f) => {
        const label = name(f.path);
        return (
          <div key={f.path} className={cn("grid gap-x-4 gap-y-1", !stacked && "sm:grid-cols-[14rem_minmax(0,1fr)]")}>
            <dt className="min-w-0 break-words text-muted-foreground">{label ?? <code className="font-mono text-xs">{f.path}</code>}</dt>
            <dd className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 font-mono text-[12.5px] [overflow-wrap:anywhere]">
              <span className="rounded bg-diff-del px-1.5 py-0.5">
                <span className="sr-only">{t("changes.was")} </span>
                {f.before === undefined ? t("changes.unset") : written(f.before)}
              </span>
              <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span className="rounded bg-diff-add px-1.5 py-0.5">
                <span className="sr-only">{t("changes.becomes")} </span>
                {f.after === undefined ? t("changes.unset") : written(f.after)}
              </span>
            </dd>
          </div>
        );
      })}
    </dl>
  );
}
