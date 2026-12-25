import { StateBar } from "@luminyra/console/charts/state-bar";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { Facts } from "@luminyra/console/facts";
import { useMediaQuery } from "@luminyra/console/lib/use-media-query";
import { moreLink, overviewColumns, Picture, Todo, Todos } from "@luminyra/console/overview";
import { PageHeader } from "@luminyra/console/page-header";
import { Figure, Figures, List, ListItem, Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { FileDiff, History, Plus, Radio, Server, Unplug } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";
import { type NodeState, nodeStates, type Overview as Stand } from "@/lib/api";
import { newName } from "@/lib/kinds";
import { nodesQuery, overviewQuery, recentRevisionsQuery } from "@/lib/queries";

import { Hosts } from "./hosts";
import { Standing } from "./standing";

const resources = ["routes", "clusters", "providers"] as const;
const tones = { current: "ok", behind: "warn", failing: "bad", offline: "off" } as const;
const late = ["failing", "behind", "offline"] as const satisfies NodeState[];

// Overview is where the configuration stands: its figures, how far it
// got, which address goes where, the latest revisions, and beside them what
// waits for somebody.
// The control plane knows no traffic, and the page says where that is.
export function Overview() {
  const { t } = useTranslation();
  const { can } = useSession();
  const o = useQuery(overviewQuery);
  const recent = useQuery(recentRevisionsQuery);
  const nodes = useQuery(nodesQuery);
  const d = o.data;
  const changes = d?.draft.changes ?? 0;
  const states = d?.nodes.states;
  const waiting = late.filter((s) => states?.[s]);
  // Where there is one column, what needs doing comes first in it.
  const wide = useMediaQuery("(min-width: 80rem)");
  const todos = (
    <Todos title={t("overview.todo")} count={waiting.length + Number(changes > 0) + Number(!!d?.consul?.error)} done={t(d && !d.nodes.total ? "overview.noGateways" : "overview.todoNone")} loading={o.isPending} error={o.error}>
      {waiting.map((s) => {
        const names = nodes.data?.items.filter((n) => n.state === s).map((n) => n.name) ?? [];
        return (
          <Todo key={s} icon={s === "offline" ? <Unplug /> : <Server />} tone={s === "failing" ? "bad" : "warn"} title={t(`overview.late.${s}`, { count: states![s] })} action={<Link to="/gateways" className={moreLink}>{t("overview.allGateways")}</Link>}>
            {names.length > 0 && names.length < 4 && <span className="font-medium">{t("overview.lateNames", { names: names.join(t("draft.summary.names")) })}</span>}{t(`overview.lateHint.${s}`)}
          </Todo>
        );
      })}
      {d?.consul?.error && <Todo tone="bad" title={t("overview.consulFailed")}>{d.consul.error}</Todo>}
      {changes > 0 && (
        <Todo icon={<FileDiff />} title={t("overview.draftChanges", { count: changes })} action={<Link to="/draft" className={moreLink}>{t("overview.review")}</Link>}>
          {t("overview.draftWaiting")}
        </Todo>
      )}
    </Todos>
  );
  return (
    <>
      <PageHeader
        title={t("nav.pages.overview")}
        actions={
          changes > 0 ? (
            <Button nativeButton={false} render={<Link to="/draft" />}><FileDiff />{t("overview.review")}</Button>
          ) : (
            can("editor") && <Button nativeButton={false} render={<Link to="/routes/$name" params={{ name: newName }} />}><Plus />{t("overview.newRoute")}</Button>
          )
        }
      />
      {!o.error && (
        <Figures columns={3} className="mb-5">
          <Figure icon={History} label={t("overview.active")} loading={o.isPending} value={d?.active ? `#${d.active.number}` : "—"} sub={d?.active && <When value={d.active.created_at} ago />} />
          <Figure icon={FileDiff} label={t("overview.unpublished")} loading={o.isPending} value={changes} sub={t(changes > 0 ? "overview.draftWaiting" : "overview.draftClean")} />
          <Figure icon={Radio} label={t("overview.onActive")} loading={o.isPending} value={d?.nodes.total ? `${d.nodes.states.current}/${d.nodes.total}` : "—"} tone={states?.failing ? "alert" : undefined} sub={waiting.length > 0 ? t(`overview.late.${waiting[0]}`, { count: states![waiting[0]] }) : undefined} />
        </Figures>
      )}
      <div className={overviewColumns}>
        <div>
          {!wide && todos}
          {!o.error && <Standing overview={d} />}
          <Hosts />
          <Section flush title={t("overview.recent")} action={<Link to="/revisions" className={moreLink}>{t("overview.allRevisions")}</Link>}>
            <ErrorAlert error={recent.error} className="m-4 w-auto sm:m-5" />
            {!recent.error && (
              <List loading={recent.isPending} empty={recent.data?.length === 0 && t("overview.noRevision")}>
                {recent.data?.map((r) => (
                  <ListItem key={r.number} className="min-h-15 gap-4">
                    <span className="w-9 shrink-0 font-medium text-muted-foreground tabular-nums">#{r.number}</span>
                    <span className="flex min-w-0 flex-1 flex-col leading-snug">
                      <Link to="/revisions/$number" params={{ number: String(r.number) }} title={r.message} className="text-link truncate font-medium">{r.message}</Link>
                      <span className="truncate text-xs text-muted-foreground">{t("overview.by", { author: r.author })}</span>
                    </span>
                    {r.number === d?.active?.number && <Badge variant="success">{t("revisions.active")}</Badge>}
                    <span className="shrink-0 text-muted-foreground"><When value={r.created_at} ago /></span>
                  </ListItem>
                ))}
              </List>
            )}
          </Section>
        </div>
        <div>
          {wide && todos}
          {!o.error && (
            <>
              {!!d?.nodes.total && <Section title={t("overview.gateways")} action={<Link to="/gateways" className={moreLink}>{t("overview.allGateways")}</Link>}>
                  <StateBar label={t("overview.gateways")} parts={nodeStates.map((s) => ({ key: s, label: t(`gateways.states.${s}`), count: states?.[s] ?? 0, tone: tones[s] }))} />
              </Section>}
              <Section title={t("overview.resourcesByKind")}>
                <div className="flex items-center gap-4">
                  <Picture />
                  <p className="text-xs text-pretty text-muted-foreground">{t("overview.noTraffic")}</p>
                </div>
                <Facts align="end" items={resources.map((k) => [<Link to={`/${k}`} className="text-link">{t(`nav.pages.${k}`)}</Link>, <span className="font-medium tabular-nums">{d ? d.resources[k] : "—"}</span>])} />
              </Section>
              {d?.consul && <Consul consul={d.consul} />}
            </>
          )}
        </div>
      </div>
    </>
  );
}

// Consul is how far the mirror got; what went wrong with it is among what
// needs doing.
function Consul({ consul: c }: { consul: NonNullable<Stand["consul"]> }) {
  const { t } = useTranslation();
  return (
    <Section title={t("overview.consul")} description={t("overview.consulNote")}>
      <div className="flex min-w-0 flex-col gap-1 text-sm">
        <span>{c.revision ? t("overview.consulAt", { number: c.revision }) : t("overview.consulNone")}</span>
        <code className="font-mono text-xs break-all text-muted-foreground">{c.key}</code>
        {c.at && <span className="text-muted-foreground"><When value={c.at} ago /></span>}
      </div>
    </Section>
  );
}
