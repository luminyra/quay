import { EntityIcon } from "@luminyra/console/entity-icon";
import { type FlowGroup, FlowGraph, FlowKey, type FlowLink, type FlowNode } from "@luminyra/console/flow-graph";
import { List, ListItem, Section } from "@luminyra/console/section";
import { Segmented } from "@luminyra/console/segmented";
import { Button } from "@luminyra/console/ui/button";
import { Link } from "@tanstack/react-router";
import { ArrowRight } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import { ChangeBadge, ChangeMark } from "@/components/badges";
import type { Change, Changed } from "@/lib/api";
import { type ChangedPlace, type ChangedWay, difference, type Named, share } from "@/lib/changes";
import { pathOf } from "@/lib/match";
import { strs } from "@/lib/spec";
import { anyHost, type Place } from "@/lib/topology";

import { FieldChanges } from "./field-changes";

type Side = "difference" | "before" | "after";

const columnOf = { host: 0, route: 1, cluster: 2, endpoint: 3 } as const;
const colorOf: Record<Change, string> = { added: "var(--success)", modified: "var(--warning)", removed: "var(--destructive)" };

// ChangeFlow draws what a set of changes does to the ways that requests take:
// those it adds, takes away or gives another share, among those it leaves as
// they are; or the same part of the configuration as it was, or as it will be.
export function ChangeFlow({ was, is, changes, title, description, linked = true }: { was: Named[]; is: Named[]; changes: Changed[]; title: string; description: string; linked?: boolean }) {
  const { t } = useTranslation();
  const [side, setSide] = useState<Side>("difference");
  const d = useMemo(() => difference(was, is, changes), [was, is, changes]);
  const places = useMemo(() => new Map(d.places.map((p) => [p.place.id, p])), [d]);

  const nodes = useMemo(
    () =>
      d.places
        .filter((p) => side === "difference" || p[side])
        .map(({ place: p, change }): FlowNode => {
          const marked = side === "difference" ? change : undefined;
          const base = {
            id: p.id,
            column: columnOf[p.kind],
            tone: marked === "removed" ? ("off" as const) : ("ok" as const),
            state: marked === "removed" ? t("changes.removed") : undefined,
            value: marked && marked !== "removed" ? <ChangeMark change={marked} /> : undefined,
          };
          switch (p.kind) {
            case "host":
              return { ...base, label: p.host === anyHost ? t("graph.anyHost") : p.host, icon: <EntityIcon kind="host" /> };
            case "route":
              return { ...base, label: pathOf(p.item.spec), sub: [p.item.name, strs(p.item.spec, "match.methods").join(" ")].filter(Boolean).join("  "), keywords: p.item.name, icon: <EntityIcon kind="route" />, group: marked ? undefined : p.group };
            case "cluster":
              return { ...base, ...(p.item ? {} : { tone: "bad" as const, state: t("graph.undefined") }), label: p.name, icon: <EntityIcon kind="cluster" /> };
            case "endpoint":
              return { ...base, label: p.address, sub: p.discoverer ? t("graph.discovered", { by: p.discoverer }) : p.zone && t("graph.zone", { zone: p.zone }), icon: <EntityIcon kind="endpoint" /> };
          }
        }),
    [d, side, t],
  );

  const links = useMemo(
    () =>
      d.ways
        .filter((w) => side === "difference" || w[side])
        .map((w): FlowLink => {
          const at = side === "difference" ? (w.after ?? w.before!) : w[side]!;
          const marked = side === "difference" ? w.change : undefined;
          return {
            from: w.from,
            to: w.to,
            value: at.value,
            color: marked ? colorOf[marked] : "var(--chart-other)",
            dashed: marked === "removed" || (at.canary && !at.percent),
            mark: marked === "modified" ? `${share(w.before!)}→${share(w.after!)}%` : w.from.startsWith("route:") && at.percent !== undefined ? `${at.percent}%` : undefined,
            tip: <span className="font-medium">{marked ? t(`draft.ways.${marked}`, { shares: shares(w), percent: share(at) }) : t("draft.ways.same")}</span>,
          };
        }),
    [d, side, t],
  );

  const groups = useMemo(() => Object.fromEntries([...d.groups].map(([id, g]): [string, FlowGroup] => [id, { label: `${g.path}…`, sub: t("graph.routes", { count: g.count }), icon: <EntityIcon kind="route" /> }])), [d, t]);

  if (d.places.length === 0) return null;
  return (
    <Section
      flush
      title={title}
      description={description}
      action={
        <Segmented
          label={t("draft.show")}
          value={side}
          onChange={setSide}
          items={(["difference", "before", "after"] as const).map((value) => ({ value, label: t(`draft.sides.${value}`) }))}
        />
      }
    >
      <FlowGraph
        toolbar={false}
        label={title}
        columns={[
          { title: t("graph.hosts"), share: 0.95 },
          { title: t("nav.pages.routes"), share: 1.2 },
          { title: t("nav.pages.clusters"), share: 0.8 },
          { title: t("graph.endpoints"), share: 1.15 },
        ]}
        nodes={nodes}
        links={links}
        groups={groups}
        table={() => <Ways places={places} ways={d.ways} side={side} />}
        detail={(n) => {
          const p = places.get(n.id);
          return p && <Detail changed={p} was={was} is={is} linked={linked} />;
        }}
        legend={
          side === "difference" ? (
            <>
              <FlowKey color={colorOf.added} width={5}>{t("changes.added")}</FlowKey>
              <FlowKey color={colorOf.modified} width={5}>{t("draft.legendShare")}</FlowKey>
              <FlowKey color={colorOf.removed} dashed>{t("changes.removed")}</FlowKey>
              <FlowKey color="var(--chart-other)">{t("draft.ways.same")}</FlowKey>
            </>
          ) : undefined
        }
      />
    </Section>
  );
}

const shares = (w: ChangedWay) => `${w.before ? share(w.before) : 0}% → ${w.after ? share(w.after) : 0}%`;

// Ways is the same as rows: where each route sends, before and after.
function Ways({ places, ways, side }: { places: Map<string, ChangedPlace>; ways: ChangedWay[]; side: Side }) {
  const { t } = useTranslation();
  const name = (id: string) => {
    const p = places.get(id)!.place;
    return p.kind === "cluster" ? p.name : "";
  };
  return (
    <List>
      {[...places.values()].map(({ place: p, change }) => {
        if (p.kind !== "route" || (side === "before" && change === "added") || (side === "after" && change === "removed")) return null;
        return (
          <ListItem key={p.id} className="items-start">
            <span className="flex min-w-0 flex-1 flex-col gap-1">
              <code className="font-mono text-[13px] [overflow-wrap:anywhere]">{pathOf(p.item.spec)}</code>
              <span className="text-xs text-muted-foreground">{[strs(p.item.spec, "match.hosts").join(", ") || t("graph.anyHost"), p.item.name].join("  ")}</span>
              {ways
                .filter((w) => w.from === p.id && (side === "difference" || w[side]))
                .map((w) => (
                  <span key={w.to} className="flex flex-wrap items-center gap-x-2">
                    <ArrowRight className="size-3.5 text-muted-foreground" aria-hidden="true" />
                    <span className={side === "difference" && w.change === "removed" ? "line-through" : undefined}>{name(w.to)}</span>
                    <span className="text-xs text-muted-foreground tabular-nums">{side === "difference" ? (w.change ? shares(w) : `${share(w.after!)}%`) : `${share(w[side]!)}%`}</span>
                  </span>
                ))}
            </span>
            {side === "difference" && <ChangeBadge change={change} />}
          </ListItem>
        );
      })}
    </List>
  );
}

function Detail({ changed: { place: p, change }, was, is, linked }: { changed: ChangedPlace; was: Named[]; is: Named[]; linked: boolean }) {
  const { t } = useTranslation();
  const of = (p: Place) => (p.kind === "route" ? { kind: "route" as const, name: p.item.name } : p.kind === "cluster" ? { kind: "cluster" as const, name: p.name } : undefined);
  const at = of(p);
  const find = (rs: Named[]) => rs.find((r) => r.kind === at?.kind && r.name === at.name)?.spec;
  const [before, after] = [find(was), find(is)];
  return (
    <>
      {change ? <ChangeBadge change={change} /> : <p className="text-muted-foreground">{t("draft.untouched")}</p>}
      {change === "modified" && before && after && <FieldChanges before={before} after={after} stacked />}
      {linked && at && change !== "removed" && (
        <Button size="sm" variant="outline" className="justify-between" nativeButton={false} render={<Link to={at.kind === "route" ? "/routes/$name" : "/clusters/$name"} params={{ name: at.name }} />}>
          {t(at.kind === "route" ? "graph.openRoute" : "graph.openCluster")}
          <ArrowRight />
        </Button>
      )}
    </>
  );
}
