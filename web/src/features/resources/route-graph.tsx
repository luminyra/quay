import { EntityIcon } from "@luminyra/console/entity-icon";
import { Facts } from "@luminyra/console/facts";
import { type FlowGroup, FlowGraph, FlowKey, type FlowLink, type FlowNode } from "@luminyra/console/flow-graph";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Link } from "@tanstack/react-router";
import { FileDiff, Gauge, Globe, LockKeyhole, LockKeyholeOpen, Pencil, Plus, TriangleAlert } from "lucide-react";
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";

import { ChangeBadge, ChangeMark } from "@/components/badges";
import type { Change, Item, Problem } from "@/lib/api";
import { newName } from "@/lib/kinds";
import { pathOf } from "@/lib/match";
import { get, str, strs } from "@/lib/spec";
import { anyHost, type Place, topology } from "@/lib/topology";

import { useAddress } from "./address";
import type { Asking } from "./form-def";
import { useLimits } from "./policies";

const columnOf = { host: 0, route: 1, cluster: 2, endpoint: 3 } as const;

// Clusters take the chart colors in the order of their names, so that a way
// can be followed by eye from its host to where it runs; past six they are
// gray, and the names tell them apart.
export function clusterColors(items: Item[]): Map<string, string> {
  const names = items.filter((i) => i.kind === "cluster").map((i) => i.name).sort();
  return new Map(names.map((n, i) => [n, i < 6 ? `var(--chart-${i + 1})` : "var(--chart-other)"]));
}

// RouteGraph is the whole configuration at a glance: which address goes where.
// Its search takes a full address too, and says which route the gateway would
// pick for it.
export function RouteGraph({ items, problems, table, editable, initial }: { items: Item[]; problems: Problem[]; table: (kept: Set<string>) => ReactNode; editable: boolean; initial?: "graph" | "table" }) {
  const { t } = useTranslation();
  const graph = useMemo(() => topology(items, problems), [items, problems]);
  const colors = useMemo(() => clusterColors(items), [items]);
  const places = useMemo(() => new Map(graph.places.map((p) => [p.id, p])), [graph]);

  const nodes = useMemo(
    () =>
      graph.places.map((p): FlowNode => {
        const base = { id: p.id, column: columnOf[p.kind] };
        switch (p.kind) {
          case "host":
            return { ...base, label: p.host === anyHost ? t("graph.anyHost") : p.host, sub: t("graph.routes", { count: p.routes }), icon: <EntityIcon kind="host" /> };
          case "route": {
            const methods = strs(p.item.spec, "match.methods").join(" ");
            const removed = p.item.change === "removed";
            return {
              ...base,
              label: pathOf(p.item.spec),
              sub: [p.item.name, methods].filter(Boolean).join("  "),
              icon: <EntityIcon kind="route" />,
              tone: removed ? "off" : p.problems.length ? "bad" : "ok",
              state: removed ? t("graph.removed") : p.problems[0]?.message,
              value: <Marks item={p.item} />,
              keywords: p.item.name,
              group: p.group,
            };
          }
          case "cluster":
            return {
              ...base,
              label: p.name,
              sub: p.item && t("graph.clusterLine", { protocol: str(p.item.spec, "protocol") || "http1", count: p.routes }),
              icon: <EntityIcon kind="cluster" color={colors.get(p.name)} />,
              tone: !p.item || p.problems.length ? "bad" : p.item.change === "removed" ? "off" : "ok",
              state: !p.item ? t("graph.undefined") : p.item.change === "removed" ? t("graph.removed") : p.problems[0]?.message,
              value: p.item?.change && p.item.change !== "removed" ? <ChangeMark change={p.item.change} /> : undefined,
            };
          case "endpoint":
            return { ...base, label: p.address, sub: p.discoverer ? t("graph.discovered", { by: p.discoverer }) : p.zone && t("graph.zone", { zone: p.zone }), icon: <EntityIcon kind="endpoint" color={colors.get(p.cluster)} /> };
        }
      }),
    [graph, colors, t],
  );

  const links = useMemo(
    () =>
      graph.ways.map((w): FlowLink => {
        const to = places.get(w.to);
        const from = places.get(w.from);
        const cluster = to?.kind === "cluster" ? to.name : from?.kind === "cluster" ? from.name : from?.kind === "host" && to?.kind === "route" && to.clusters.length === 1 ? to.clusters[0] : undefined;
        return {
          from: w.from,
          to: w.to,
          value: w.value,
          // What goes to several clusters is in the color of none.
          color: (cluster && colors.get(cluster)) ?? "var(--chart-other)",
          dashed: w.canary && !w.percent,
          mark: w.percent === undefined ? undefined : `${w.percent}%`,
          tone: w.undefined ? "bad" : w.removed ? "off" : "ok",
          tip: (
            <>
              {w.percent !== undefined && <span className="font-medium">{t("graph.share", { percent: w.percent })}</span>}
              {w.canary && <span>{t("graph.canary")}</span>}
              {w.percent === undefined && !w.canary && from?.kind === "cluster" && <span>{t("graph.balanced")}</span>}
              {w.percent === undefined && !w.canary && from?.kind === "route" && <span>{t("graph.everything")}</span>}
            </>
          ),
        };
      }),
    [graph, places, colors, t],
  );

  const groups = useMemo(
    () => Object.fromEntries([...graph.groups].map(([id, g]): [string, FlowGroup] => [id, { label: `${g.path}…`, sub: t("graph.routes", { count: g.count }), icon: <EntityIcon kind="route" /> }])),
    [graph, t],
  );

  const matches = useAddress(items, nodeOf);

  return (
    <FlowGraph
      label={t("graph.label")}
      initial={initial}
      columns={[
        { title: t("graph.hosts"), share: 1.05 },
        { title: t("nav.pages.routes"), share: 1.25 },
        { title: t("nav.pages.clusters"), share: 0.85 },
        { title: t("graph.endpoints"), share: 1.1 },
      ]}
      nodes={nodes}
      links={links}
      groups={groups}
      search={t("graph.search")}
      matches={matches}
      filters={[
        { id: "problems", label: t("graph.withProblems"), icon: <TriangleAlert />, test: (n) => n.tone === "bad" },
        { id: "changed", label: t("resources.change"), icon: <FileDiff />, test: (n) => !!changeOf(places.get(n.id)) },
        {
          id: "public",
          label: t("routes.public"),
          icon: <LockKeyholeOpen />,
          test: (n) => {
            const p = places.get(n.id);
            return p?.kind === "route" && get(p.item.spec, "plugins.auth.public") === true;
          },
        },
      ]}
      table={table}
      detail={(n) => {
        const p = places.get(n.id);
        return p && <Detail place={p} editable={editable} />;
      }}
      legend={
        <>
          <FlowKey color="var(--chart-1)" width={5}>
            {t("graph.legendWidth")}
          </FlowKey>
          {graph.ways.some((w) => w.canary && !w.percent) && <FlowKey dashed color="var(--chart-other)">{t("graph.canary")}</FlowKey>}
          <span className="inline-flex items-center gap-1.5">
            <LockKeyhole className="size-3.5" aria-hidden="true" />
            {t("routes.authenticated")}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <LockKeyholeOpen className="size-3.5" aria-hidden="true" />
            {t("routes.public")}
          </span>
          <span className="inline-flex items-center gap-1.5">
            <Gauge className="size-3.5" aria-hidden="true" />
            {t("routes.rateLimits")}
          </span>
        </>
      }
    />
  );
}

const nodeOf = (route: Item) => [`route:${route.name}`];
const changeOf = (p?: Place): Change | undefined => (p?.kind === "route" || p?.kind === "cluster" ? p.item?.change : undefined);

// Marks are who may call a route, whether it is limited and whether the draft
// changes it, as icons at its edge.
function Marks({ item }: { item: Item }) {
  const { t } = useTranslation();
  const open = get(item.spec, "plugins.auth.public") === true;
  const Lock = open ? LockKeyholeOpen : LockKeyhole;
  return (
    <>
      {item.change && item.change !== "removed" && <ChangeMark change={item.change} />}
      {!!get(item.spec, "plugins.rate_limit") && <Gauge aria-label={t("routes.rateLimits")} />}
      <Lock aria-label={t(open ? "routes.public" : "routes.authenticated")} />
    </>
  );
}

// Detail is what is known of a node of the graph, and the way to change it.
function Detail({ place: p, editable }: { place: Place; editable: boolean }) {
  const { t } = useTranslation();
  const limits = useLimits();
  switch (p.kind) {
    case "host":
      return (
        <>
          <p className="text-muted-foreground">{t("graph.hostNote", { count: p.routes })}</p>
          {editable && <NewRoute search={p.host === anyHost ? {} : { host: p.host }} label={t("graph.newHere")} />}
        </>
      );
    case "route": {
      const s = p.item.spec;
      const open = get(s, "plugins.auth.public") === true;
      return (
        <>
          {p.problems.map((x) => (
            <p key={x.message} className="flex gap-2 text-destructive">
              <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden="true" />
              {x.message}
            </p>
          ))}
          <Facts
            items={[
              [t("common.name"), p.item.name],
              [t("routes.methods"), strs(s, "match.methods").join(", ") || t("graph.anyMethod")],
              [t("routes.callers"), open ? t("routes.public") : strs(s, "plugins.auth.providers").join(", ")],
              [t("routes.rateLimits"), limits(s) || t("graph.unlimited")],
              !!p.item.change && [t("resources.change"), <ChangeBadge change={p.item.change} />],
            ]}
          />
          {p.item.change !== "removed" && <Open to="/routes/$name" name={p.item.name} editable={editable} />}
        </>
      );
    }
    case "cluster":
      if (!p.item)
        return (
          <>
            <p className="text-destructive">{t("graph.undefinedNote")}</p>
            {editable && (
              <Button size="sm" nativeButton={false} render={<Link to="/clusters/$name" params={{ name: newName }} />}>
                <Plus />
                {t("clusters.add")}
              </Button>
            )}
          </>
        );
      return (
        <>
          <Facts
            items={[
              [t("clusters.protocol"), str(p.item.spec, "protocol") || "http1"],
              [t("clusters.balancing"), t(`clusters.policies.${(str(p.item.spec, "load_balancing.policy") || "round_robin") as "round_robin"}`)],
              [t("clusters.health"), get(p.item.spec, "health_check") ? [str(p.item.spec, "health_check.type"), str(p.item.spec, "health_check.path")].filter(Boolean).join(" ") : <Badge variant="secondary">{t("graph.unchecked")}</Badge>],
              !!p.item.change && [t("resources.change"), <ChangeBadge change={p.item.change} />],
            ]}
          />
          {p.item.change !== "removed" && (
            <div className="flex flex-wrap gap-2">
              <Open to="/clusters/$name" name={p.name} editable={editable} />
              {editable && <NewRoute search={{ cluster: p.name }} label={t("graph.newTo")} />}
            </div>
          )}
        </>
      );
    case "endpoint":
      return (
        <>
          <p className="text-muted-foreground">{p.discoverer ? t("graph.discoveryNote", { by: p.discoverer }) : t("graph.endpointNote", { cluster: p.cluster })}</p>
          <Open to="/clusters/$name" name={p.cluster} editable={editable} />
        </>
      );
  }
}

function NewRoute({ search, label }: { search: Asking; label: string }) {
  return (
    <Button size="sm" variant="outline" nativeButton={false} render={<Link to="/routes/$name" params={{ name: newName }} search={search} />}>
      <Plus />
      {label}
    </Button>
  );
}

function Open({ to, name, editable }: { to: "/routes/$name" | "/clusters/$name"; name: string; editable: boolean }) {
  const { t } = useTranslation();
  return (
    <Button size="sm" variant="outline" nativeButton={false} render={<Link to={to} params={{ name }} />}>
      {editable ? <Pencil /> : <Globe />}
      {t(to === "/routes/$name" ? (editable ? "graph.editRoute" : "graph.openRoute") : editable ? "graph.editCluster" : "graph.openCluster")}
    </Button>
  );
}
