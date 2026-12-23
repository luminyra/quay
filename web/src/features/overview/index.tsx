import { DocumentTitle } from "@luminyra/console/console";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { cn } from "cn";
import { ArrowRight, Boxes, CircleAlert, CircleCheck, FileDiff, KeyRound, type LucideIcon, Route as RouteIcon } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { StateBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import { nodeStates, type Revision } from "@/lib/api";
import { shortSHA } from "@/lib/format";
import { overviewQuery, recentRevisionsQuery } from "@/lib/queries";

const resources: { key: "routes" | "clusters" | "providers"; icon: LucideIcon }[] = [
  { key: "routes", icon: RouteIcon },
  { key: "clusters", icon: Boxes },
  { key: "providers", icon: KeyRound },
];

// Overview is where the configuration stands: the active revision, what
// the draft would change, how much there is, and whether the gateways run
// what was published.
export function Overview() {
  const { t } = useTranslation();
  const { me } = useSession();
  const o = useQuery(overviewQuery);
  const recent = useQuery(recentRevisionsQuery);
  const data = o.data;
  const active = data?.active;
  const nodes = data?.nodes;
  const changes = data?.draft.changes ?? 0;
  const behind = nodes ? nodes.total - nodes.states.current : 0;
  const failing = nodes?.states.failing ?? 0;
  return (
    <>
      <DocumentTitle>{t("nav.pages.overview")}</DocumentTitle>
      <section className="ticket mb-6 grid overflow-hidden rounded-3xl bg-ticket [--art:17rem] [--notch:12px] [--stub:calc(100%-var(--art))] max-lg:mask-none lg:grid-cols-[1fr_var(--art)] xl:[--art:24rem]">
        <div className="flex min-w-0 flex-col p-5 sm:p-8 xl:p-10">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="min-w-0">
              <h1 className="text-title">{t("nav.pages.overview")}</h1>
              <p className="mt-1 max-w-xl text-pretty text-muted-foreground">{t("overview.hello", { name: me.name.replace(/^key:/, "") })}</p>
            </div>
            {changes > 0 && (
              <Button nativeButton={false} render={<Link to="/draft" />}>
                <FileDiff data-icon="inline-start" />
                {t("overview.review")}
              </Button>
            )}
          </div>
          <ul className="mt-8 grid flex-1 content-end gap-x-8 sm:grid-cols-3">
            <Stand to={active ? `/revisions/${active.number}` : "/revisions"} value={active ? `#${active.number}` : "—"} loading={o.isPending} title={t("overview.active")} note={active ? active.message : t("overview.nothingPublished")} sub={active && <When value={active.created_at} ago />} />
            <Stand to="/draft" value={changes} tone={changes > 0 ? "text-warning" : undefined} loading={o.isPending} title={t("overview.unpublished")} note={changes === 0 ? t("overview.draftClean") : t("overview.draftWaiting")} />
            <Stand
              to="/gateways"
              value={nodes?.total ? `${nodes.states.current}/${nodes.total}` : "—"}
              tone={!nodes?.total ? undefined : failing > 0 ? "text-destructive" : behind > 0 ? "text-warning" : "text-success"}
              loading={o.isPending}
              title={t("overview.onActive")}
              note={!nodes?.total ? t("overview.noGateways") : behind === 0 ? t("overview.allCurrent", { count: nodes.total }) : t("overview.notCurrent", { count: behind, total: nodes.total })}
            />
          </ul>
        </div>
        <div className="drawing hidden items-center border-l-2 border-dashed border-background lg:grid">
          <img src={`${import.meta.env.BASE_URL}cover.webp`} alt="" width={640} height={480} className="w-full" />
        </div>
      </section>
      <ErrorAlert error={o.error} className="mb-4" />
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
        <Section
          className="lg:col-span-7 lg:self-start"
          title={t("overview.recent")}
          action={
            <Button variant="ghost" size="sm" className="max-sm:-ml-3 max-sm:self-start" nativeButton={false} render={<Link to="/revisions" />}>
              {t("overview.allRevisions")}
              <ArrowRight />
            </Button>
          }
        >
          <ErrorAlert error={recent.error} />
          {recent.isPending ? (
            <Skeleton className="h-40 w-full" />
          ) : recent.data?.length ? (
            <ul className="flex flex-col gap-2">
              {recent.data.map((r) => (
                <RevisionRow key={r.number} revision={r} active={r.number === active?.number} />
              ))}
            </ul>
          ) : (
            !recent.error && <p className="text-sm text-muted-foreground">{t("overview.noRevision")}</p>
          )}
        </Section>
        <div className="flex min-w-0 flex-col gap-6 lg:col-span-5">
          <Section
            title={t("overview.gateways")}
            action={
              <Button variant="ghost" size="sm" className="max-sm:-ml-3 max-sm:self-start" nativeButton={false} render={<Link to="/gateways" />}>
                {t("overview.allGateways")}
                <ArrowRight />
              </Button>
            }
          >
            <Facts align="end" items={nodeStates.map((s) => [<StateBadge state={s} />, <span className={cn("tabular-nums", nodes?.states[s] ? "font-medium" : "text-muted-foreground")}>{nodes?.states[s] ?? 0}</span>])} />
          </Section>
          <Section title={t("overview.resourcesByKind")}>
            <ul className="flex flex-col gap-2">
              {resources.map(({ key, icon: Icon }) => (
                <li key={key}>
                  <Link to={`/${key}`} className="group flex items-center gap-3 rounded-xl border p-3 outline-ring transition-colors hover:border-input hover:bg-muted/50 focus-visible:outline-2">
                    <span className="grid size-9 shrink-0 place-items-center rounded-lg bg-brand-wash text-brand-ink" aria-hidden="true">
                      <Icon className="size-4" />
                    </span>
                    <span className="min-w-0 flex-1 truncate font-medium">{t(`nav.pages.${key}`)}</span>
                    <span className="font-medium tabular-nums">{data?.resources[key] ?? 0}</span>
                    <ArrowRight className="size-4 text-muted-foreground transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
                  </Link>
                </li>
              ))}
            </ul>
          </Section>
          {data?.consul && (
            <Section title={t("overview.consul")} description={t("overview.consulNote")}>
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
            </Section>
          )}
        </div>
      </div>
    </>
  );
}

// Stand is one thing to know at a glance: its figure, what it means, and
// the page that has more behind it.
function Stand({ to, value, tone, loading, title, note, sub }: { to: string; value: ReactNode; tone?: string; loading: boolean; title: string; note: string; sub?: ReactNode }) {
  return (
    <li className="min-w-0 border-t border-ticket-line pt-3 pb-4">
      <Link to={to as "/"} className="group flex flex-col gap-0.5 rounded-md outline-ring focus-visible:outline-2 focus-visible:outline-offset-4">
        <span className="flex items-center gap-1 text-sm text-muted-foreground transition-colors group-hover:text-foreground">
          <span className="truncate">{title}</span>
          <ArrowRight className="size-3.5 shrink-0 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
        </span>
        {loading ? (
          <Skeleton className="mt-1 h-9 w-20 bg-ticket-line/60" />
        ) : (
          <>
            <span className={cn("mt-1 truncate text-[1.75rem] leading-9 font-bold font-stretch-semi-condensed tabular-nums", tone)}>{value}</span>
            <span className="line-clamp-2 text-sm text-pretty text-muted-foreground">{note}</span>
            {sub && <span className="text-xs text-muted-foreground">{sub}</span>}
          </>
        )}
      </Link>
    </li>
  );
}

function RevisionRow({ revision: r, active }: { revision: Revision; active: boolean }) {
  const { t } = useTranslation();
  return (
    <li>
      <Link to="/revisions/$number" params={{ number: String(r.number) }} className="group flex items-center gap-3 rounded-xl border p-3 outline-ring transition-colors hover:border-input hover:bg-muted/50 focus-visible:outline-2">
        <span className="grid h-9 min-w-9 shrink-0 place-items-center rounded-lg bg-muted px-2 text-sm font-semibold text-muted-foreground tabular-nums">#{r.number}</span>
        <span className="flex min-w-0 flex-1 flex-col">
          <span className="truncate font-medium">{r.message}</span>
          <span className="flex flex-wrap items-center gap-x-2 text-xs text-muted-foreground">
            <span>{t("overview.by", { author: r.author })}</span>
            <When value={r.created_at} ago />
            <code className="font-mono max-sm:hidden">{shortSHA(r.sha256)}</code>
          </span>
        </span>
        {active && <Badge variant="success">{t("revisions.active")}</Badge>}
        <ArrowRight className="size-4 text-muted-foreground transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
      </Link>
    </li>
  );
}
