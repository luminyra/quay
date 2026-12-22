import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, CircleAlert, CircleCheck, FileDiff, KeyRound, type LucideIcon, Route as RouteIcon } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import { StateBadge } from "@/components/badges";
import { ErrorAlert } from "@/components/error-alert";
import { Facts } from "@/components/facts";
import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { When } from "@/components/when";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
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
      <PageHeader
        title={t("nav.pages.overview")}
        description={t("overview.hello", { name: me.name.replace(/^key:/, "") })}
        actions={
          changes > 0 && (
            <Button nativeButton={false} render={<Link to="/draft" />}>
              <FileDiff data-icon="inline-start" />
              {t("overview.review")}
            </Button>
          )
        }
      />
      <ErrorAlert error={o.error} className="mb-4" />
      <ul className="mb-8 grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {o.isPending && Array.from({ length: 3 }, (_, i) => <Skeleton key={i} className="h-28 rounded-2xl" />)}
        {data && (
          <>
            <Pass to={active ? `/revisions/${active.number}` : "/revisions"} stub={active ? `#${active.number}` : "—"} ink="blue" title={t("overview.active")} note={active ? active.message : t("overview.nothingPublished")} sub={active && <When value={active.created_at} ago />} />
            <Pass to="/draft" stub={changes} ink={changes > 0 ? "amber" : "slate"} title={t("overview.unpublished")} note={changes === 0 ? t("overview.draftClean") : t("overview.draftWaiting")} />
            <Pass
              to="/gateways"
              stub={nodes?.total ? `${nodes.states.current}/${nodes.total}` : "—"}
              ink={!nodes?.total ? "slate" : failing > 0 ? "red" : behind > 0 ? "amber" : "green"}
              title={t("overview.onActive")}
              note={!nodes?.total ? t("overview.noGateways") : behind === 0 ? t("overview.allCurrent", { count: nodes.total }) : t("overview.notCurrent", { count: behind, total: nodes.total })}
            />
          </>
        )}
      </ul>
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
            <Facts items={nodeStates.map((s) => ({ key: s, label: <StateBadge state={s} />, value: <span className={cn("tabular-nums", nodes?.states[s] ? "font-medium" : "text-muted-foreground")}>{nodes?.states[s] ?? 0}</span> }))} />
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

// What a stub's color says, each dark enough for white on it.
const inks = { blue: "bg-[#2558e8]", green: "bg-[#0e7a72]", amber: "bg-[#c2470f]", red: "bg-[#c0262d]", slate: "bg-[#5a6785]" } as const;

// Pass is one thing to know at a glance: its figure on the stub, what it
// means beside it, and the page that has more.
function Pass({ to, stub, ink, title, note, sub }: { to: string; stub: ReactNode; ink: keyof typeof inks; title: string; note: string; sub?: ReactNode }) {
  return (
    <li className="min-w-0">
      <Link to={to as "/"} className="pass [--notch:7px] [--stub:5rem] group grid h-full min-h-28 grid-cols-[var(--stub)_1fr] overflow-hidden rounded-2xl bg-muted ring-ring outline-none ring-inset focus-visible:ring-2">
        <span className={cn("grid place-items-center border-r-2 border-dashed border-card text-xl font-semibold text-white tabular-nums", inks[ink])}>{stub}</span>
        <span className="flex min-w-0 flex-col justify-center gap-1 px-5 py-4">
          <span className="truncate text-section transition-colors group-hover:text-brand-ink">{title}</span>
          <span className="line-clamp-2 text-sm text-muted-foreground">{note}</span>
          {sub && <span className="text-sm text-muted-foreground">{sub}</span>}
        </span>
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
