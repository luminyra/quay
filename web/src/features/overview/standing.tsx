import { EntityIcon } from "@luminyra/console/entity-icon";
import { FlowEmpty } from "@luminyra/console/flow-empty";
import { type FlowGroup, FlowGraph, FlowKey, type FlowLink, type FlowNode } from "@luminyra/console/flow-graph";
import { List, ListItem, Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Boxes, Database, FileDiff, FileUp, History } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { StateBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import type { GatewayNode, NodeState, Overview } from "@/lib/api";
import { newName } from "@/lib/kinds";
import { nodesQuery, recentRevisionsQuery } from "@/lib/queries";

const tones = { current: "ok", behind: "warn", failing: "bad", offline: "off" } as const satisfies Record<NodeState, FlowNode["tone"]>;

// Standing draws how far the configuration got: the draft, the revisions that
// gateways run, and the gateways on each.
export function Standing({ overview: d }: { overview?: Overview }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const nodesList = useQuery(nodesQuery);
  const recent = useQuery(recentRevisionsQuery);
  const gateways = useMemo(() => nodesList.data?.items ?? [], [nodesList.data]);

  const { nodes, links, groups } = useMemo(() => {
    const active = d?.active?.number ?? 0;
    const changes = d?.draft.changes ?? 0;
    const numbers = [...new Set([active, ...gateways.map((g) => g.revision)])].filter(Boolean).sort((a, b) => b - a);
    const message = (n: number) => (n === active ? d?.active?.message : recent.data?.find((r) => r.number === n)?.message);
    const nodes: FlowNode[] = [
      { id: "draft", column: 0, label: t("nav.pages.draft"), sub: changes ? t("overview.draftSome", { count: changes }) : t("overview.draftClean"), icon: <EntityIcon kind="template" mark={<FileDiff />} /> },
      ...numbers.map((n): FlowNode => ({
        id: `revision:${n}`,
        column: 1,
        label: `#${n}  ${message(n) ?? ""}`,
        sub: n === active ? t("revisions.active") : undefined,
        icon: <EntityIcon kind="template" mark={<History />} color={n === active ? "var(--chart-solo)" : undefined} />,
        tone: n === active ? "ok" : "warn",
        state: n === active ? undefined : t("overview.oldRevision"),
      })),
      ...gateways.map((g): FlowNode => ({ id: `gateway:${g.name}`, column: 2, label: g.name, sub: g.address, icon: <EntityIcon kind="gateway" />, tone: tones[g.state], state: g.state === "current" ? undefined : t(`gateways.states.${g.state}`), group: `${g.revision}/${g.state}` })),
      ...(d?.consul ? [{ id: "consul", column: 2, label: t("overview.mirror"), sub: d.consul.revision ? `#${d.consul.revision}` : t("overview.consulNone"), icon: <EntityIcon kind="gateway" mark={<Database />} />, tone: d.consul.error ? ("bad" as const) : ("ok" as const), state: d.consul.error && t("overview.consulFailed") }] : []),
    ];
    const links: FlowLink[] = [
      ...(active ? [{ from: "draft", to: `revision:${active}`, value: 0, dashed: true, color: "var(--chart-other)", tip: <span>{t("overview.afterPublish")}</span> }] : []),
      ...gateways.filter((g) => g.revision).map((g): FlowLink => ({ from: `revision:${g.revision}`, to: `gateway:${g.name}`, value: 1, color: g.revision === active ? "var(--chart-solo)" : "var(--warning)", tone: g.state === "offline" ? "off" : "ok", tip: <span>{t("overview.takes")}</span> })),
      ...(d?.consul?.revision && numbers.includes(d.consul.revision) ? [{ from: `revision:${d.consul.revision}`, to: "consul", value: 1, color: "var(--chart-solo)", tip: <span>{t("overview.consulAt", { number: d.consul.revision })}</span> }] : []),
    ];
    const count = new Map<string, GatewayNode[]>();
    for (const g of gateways) count.set(`${g.revision}/${g.state}`, [...(count.get(`${g.revision}/${g.state}`) ?? []), g]);
    const groups = Object.fromEntries([...count].map(([id, gs]): [string, FlowGroup] => [id, { label: t("nav.pages.gateways"), sub: t(`gateways.states.${gs[0].state}`), icon: <EntityIcon kind="gateway" /> }]));
    return { nodes, links, groups };
  }, [d, gateways, recent.data, t]);

  const waiting = !d || nodesList.isPending;
  return (
    <Section flush title={t("overview.standing")} description={t("overview.standingNote")}>
      {waiting ? (
        <Skeleton className="m-5 h-44" />
      ) : !d.active && gateways.length === 0 ? (
        <FlowEmpty
          columns={[
            { title: t("nav.pages.draft"), kind: "template" },
            { title: t("nav.pages.revisions"), kind: "template" },
            { title: t("nav.pages.gateways"), kind: "gateway" },
          ]}
          action={
            can("editor") && (
              <>
                <Button size="sm" nativeButton={false} render={<Link to="/clusters/$name" params={{ name: newName }} />}>
                  <Boxes />
                  {t("clusters.add")}
                </Button>
                <Button size="sm" variant="outline" nativeButton={false} render={<Link to="/draft" />}>
                  <FileUp />
                  {t("draft.import")}
                </Button>
              </>
            )
          }
        >
          {t("overview.emptyStanding")}
        </FlowEmpty>
      ) : (
        <FlowGraph
          toolbar={false}
          label={t("overview.standing")}
          columns={[{ title: t("nav.pages.draft"), share: 0.85 }, { title: t("nav.pages.revisions"), share: 1.25 }, { title: t("nav.pages.gateways") }]}
          nodes={nodes}
          links={links}
          groups={groups}
          table={() => (
            <List empty={gateways.length === 0 && t("overview.noGateways")}>
              {gateways.map((g) => (
                <ListItem key={g.name}>
                  <span className="flex min-w-0 flex-col">
                    <span className="font-medium">{g.name}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">
                      {t("gateways.revision")} {g.revision ? `#${g.revision}` : "—"}
                    </span>
                  </span>
                  <StateBadge state={g.state} />
                </ListItem>
              ))}
            </List>
          )}
          detail={(n) => {
            const [kind, name] = n.id.split(/:(.*)/);
            const g = gateways.find((x) => kind === "gateway" && x.name === name);
            if (kind === "draft") return <Go to="/draft" label={t("overview.openDraft")} />;
            if (kind === "revision")
              return (
                <Button size="sm" variant="outline" className="justify-between" nativeButton={false} render={<Link to="/revisions/$number" params={{ number: name }} />}>
                  {t("overview.openRevision")}
                  <ArrowRight />
                </Button>
              );
            return (
              <>
                {g ? (
                  <>
                    <p className="flex flex-wrap items-center gap-2 text-muted-foreground">
                      <StateBadge state={g.state} />
                      <span>
                        {t("gateways.seen")} <When value={g.seen_at} ago />
                      </span>
                    </p>
                    {g.error && <p className="break-words text-destructive">{g.error}</p>}
                    {g.state !== "current" && <p className="text-muted-foreground">{t(`overview.lateHint.${g.state}`)}</p>}
                  </>
                ) : (
                  <p className={d.consul?.error ? "break-words text-destructive" : "text-muted-foreground"}>{d.consul?.error ?? t("overview.consulNote")}</p>
                )}
                {g && <Go to="/gateways" label={t("overview.allGateways")} />}
              </>
            );
          }}
          legend={
            <>
              <FlowKey dashed color="var(--chart-other)">{t("overview.afterPublish")}</FlowKey>
              <FlowKey color="var(--chart-solo)" width={5}>{t("overview.takes")}</FlowKey>
              {gateways.some((g) => g.revision && g.revision !== d.active?.number) && <FlowKey color="var(--warning)" width={5}>{t("overview.oldRevision")}</FlowKey>}
            </>
          }
        />
      )}
    </Section>
  );
}

function Go({ to, label }: { to: "/draft" | "/gateways"; label: string }) {
  return (
    <Button size="sm" variant="outline" className="justify-between" nativeButton={false} render={<Link to={to} />}>
      {label}
      <ArrowRight />
    </Button>
  );
}
