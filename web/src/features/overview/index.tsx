import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowRight, CircleAlert, CircleCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { ErrorAlert } from "@/components/error-alert";
import { FadeIn } from "@/components/motion";
import { PageHeader } from "@/components/page-header";
import { Figure, Figures, Section } from "@/components/section";
import { When } from "@/components/when";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { nodeStates } from "@/lib/api";
import { shortSHA } from "@/lib/format";
import { overviewQuery } from "@/lib/queries";

const stateTone = { current: "bg-success", behind: "bg-warning", failing: "bg-destructive", offline: "bg-muted-foreground/40" } as const;

// Overview is where the configuration stands: the active revision, what
// the draft would change, how much there is, and whether the gateways run
// what was published.
export function Overview() {
  const { t } = useTranslation();
  const o = useQuery(overviewQuery);
  const data = o.data;
  const active = data?.active;
  const nodes = data?.nodes;
  const behind = nodes ? nodes.total - nodes.states.current : 0;
  return (
    <>
      <PageHeader title={t("nav.pages.overview")} description={t("overview.description")} />
      <ErrorAlert error={o.error} className="mb-4" />
      <div className="flex flex-col gap-10">
        <Card className="gap-0 overflow-hidden py-0">
          {o.isPending ? (
            <Skeleton className="m-5 h-24" />
          ) : active ? (
            <FadeIn className="grid gap-4 p-5 sm:grid-cols-[auto_1fr] sm:gap-8 sm:p-6">
              <div className="flex flex-col">
                <span className="text-sm text-muted-foreground">{t("overview.active")}</span>
                <Link to="/revisions/$number" params={{ number: String(active.number) }} className="text-figure font-stretch-semi-condensed text-link tabular-nums hover:underline">
                  #{active.number}
                </Link>
              </div>
              <div className="flex min-w-0 flex-col justify-end gap-1.5">
                <p className="text-section break-words">{active.message}</p>
                <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
                  <span>{t("overview.by", { author: active.author })}</span>
                  <When value={active.created_at} ago />
                  <span className="font-mono">{shortSHA(active.sha256)}</span>
                  {active.restored_from ? <span>{t("revisions.restoredFrom", { number: active.restored_from })}</span> : null}
                </p>
              </div>
            </FadeIn>
          ) : (
            <p className="p-6 text-sm text-muted-foreground">{t("overview.noRevision")}</p>
          )}
          {data && (
            <div className={cn("flex flex-wrap items-center justify-between gap-3 border-t px-5 py-3 sm:px-6", data.draft.changes > 0 && "bg-lamp-wash")}>
              <span className="text-sm">{data.draft.changes > 0 ? t("overview.draftChanges", { count: data.draft.changes }) : t("overview.draftClean")}</span>
              {data.draft.changes > 0 && (
                <Button size="sm" variant="outline" nativeButton={false} render={<Link to="/draft" />}>
                  {t("overview.review")}
                  <ArrowRight data-icon="inline-end" />
                </Button>
              )}
            </div>
          )}
        </Card>

        <Section title={t("overview.resources")}>
          <Figures className="grid-cols-3 lg:grid-cols-3">
            {(["routes", "clusters", "providers"] as const).map((k) => (
              <Link key={k} to={`/${k}`} className="outline-ring transition-colors hover:bg-muted/50 focus-visible:outline-2">
                <Figure label={t(`nav.pages.${k}`)} value={data?.resources[k] ?? 0} loading={o.isPending} />
              </Link>
            ))}
          </Figures>
        </Section>

        <Section
          title={t("overview.gateways")}
          description={nodes ? (nodes.total === 0 ? t("overview.noGateways") : behind === 0 ? t("overview.allCurrent", { count: nodes.total }) : t("overview.notCurrent", { count: behind, total: nodes.total })) : undefined}
          action={
            <Button size="sm" variant="ghost" nativeButton={false} render={<Link to="/gateways" />}>
              {t("overview.allGateways")}
              <ArrowRight data-icon="inline-end" />
            </Button>
          }
        >
          <Figures>
            {nodeStates.map((s) => (
              <Figure
                key={s}
                label={t(`gateways.states.${s}`)}
                loading={o.isPending}
                tone={s === "failing" && (nodes?.states.failing ?? 0) > 0 ? "alert" : undefined}
                value={
                  <span className="inline-flex items-center gap-2.5">
                    <span className={cn("size-2.5 rounded-full", stateTone[s])} aria-hidden="true" />
                    {nodes?.states[s] ?? 0}
                  </span>
                }
              />
            ))}
          </Figures>
        </Section>

        {data?.consul && (
          <Section title={t("overview.consul")} description={t("overview.consulNote")}>
            <Card size="sm" className="px-5">
              <div className="flex items-start gap-3">
                {data.consul.error ? <CircleAlert className="mt-0.5 size-4 shrink-0 text-destructive" /> : <CircleCheck className="mt-0.5 size-4 shrink-0 text-success" />}
                <div className="flex min-w-0 flex-col gap-1 text-sm">
                  <span>
                    {data.consul.revision ? t("overview.consulAt", { number: data.consul.revision }) : t("overview.consulNone")} <code className="font-mono text-xs text-muted-foreground">{data.consul.key}</code>
                  </span>
                  {data.consul.error && <span className="break-words text-destructive">{data.consul.error}</span>}
                  {data.consul.at && <When value={data.consul.at} ago />}
                </div>
              </div>
            </Card>
          </Section>
        )}
      </div>
    </>
  );
}
