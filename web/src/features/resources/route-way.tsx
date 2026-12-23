import { EntityIcon } from "@luminyra/console/entity-icon";
import { type Fact, Facts } from "@luminyra/console/facts";
import { FlowGraph, FlowKey, type FlowLink, type FlowNode } from "@luminyra/console/flow-graph";
import { Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Pencil, TriangleAlert } from "lucide-react";
import { type ReactNode, useMemo } from "react";
import { useTranslation } from "react-i18next";

import type { Item } from "@/lib/api";
import { pathOf } from "@/lib/match";
import { get, type Obj, str, strs } from "@/lib/spec";
import { anyHost, topology } from "@/lib/topology";

import { useLimits, useMorePolicies } from "./policies";
import { clusterColors } from "./route-graph";

// The section of the form that a step is set in.
export type Step = "match" | "auth" | "rateLimits" | "target";

// RouteWay draws the way of a route's requests: the address they are sent to,
// what is asked of them, the clusters they are shared among and the addresses
// behind these. It follows the form as it is filled in, and says what is still
// missing where it will stand. edit goes to a step in the form.
export function RouteWay({ spec, others, edit }: { spec: Obj; others: Item[]; edit?: (step: Step) => void }) {
  const { t } = useTranslation();
  const limits = useLimits();
  const more = useMorePolicies();
  const colors = useMemo(() => clusterColors(others), [others]);

  const open = get(spec, "plugins.auth.public") === true;
  const providers = strs(spec, "plugins.auth.providers");
  const auth = open ? t("routes.public") : providers.length ? providers.join(", ") : "";
  const limited = limits(spec);
  const rest = more(spec);

  const { nodes, links, steps } = useMemo(() => {
    const clusters = others.filter((o) => o.kind === "cluster" && o.change !== "removed");
    const self: Item = { kind: "route", name: str(spec, "name") || "~", spec, version: 0 };
    const all = topology([self, ...clusters]);
    const reached = new Set(all.ways.filter((w) => w.from.startsWith("route:")).map((w) => w.to));
    const hosts = all.places.filter((p) => p.kind === "host");
    const to = all.places.filter((p) => p.kind === "cluster" && reached.has(p.id));
    const ends = all.places.filter((p) => p.kind === "endpoint" && reached.has(`cluster:${p.cluster}`));
    const methods = strs(spec, "match.methods").join(" ") || t("graph.anyMethod");
    const gate = "gate";
    const colorOf = (cluster: string) => colors.get(cluster) ?? "var(--chart-other)";

    const nodes: FlowNode[] = [
      ...hosts.map((p): FlowNode => ({ id: p.id, column: 0, label: p.kind === "host" && p.host !== anyHost ? p.host : t("graph.anyHost"), sub: `${pathOf(spec)}  ${methods}`, icon: <EntityIcon kind="host" /> })),
      { id: gate, column: 1, label: auth || t("graph.noAuth"), sub: limited || t("graph.noLimit"), icon: <EntityIcon kind={open ? "host" : "policy"} />, tone: auth ? "ok" : "warn", state: auth ? undefined : t("graph.noAuthNote"), value: rest.length ? `+${rest.length}` : undefined },
      ...to.map((p): FlowNode => {
        const c = p as Extract<typeof p, { kind: "cluster" }>;
        return { id: c.id, column: 2, label: c.name, sub: str(c.item?.spec, "protocol") || "http1", icon: <EntityIcon kind="cluster" color={colorOf(c.name)} />, tone: c.item ? "ok" : "bad", state: c.item ? undefined : t("graph.undefined") };
      }),
      ...ends.map((p): FlowNode => {
        const e = p as Extract<typeof p, { kind: "endpoint" }>;
        return { id: e.id, column: 3, label: e.address, sub: e.discoverer ? t("graph.discovered", { by: e.discoverer }) : e.zone && t("graph.zone", { zone: e.zone }), icon: <EntityIcon kind="endpoint" color={colorOf(e.cluster)} /> };
      }),
    ];
    const none = "none";
    if (to.length === 0) nodes.push({ id: none, column: 2, label: t("graph.noTarget"), icon: <EntityIcon kind="cluster" />, tone: "warn", state: t("graph.noTargetNote") });
    const links: FlowLink[] = [
      ...hosts.map((p): FlowLink => ({ from: p.id, to: gate, value: 1 / hosts.length, color: "var(--chart-other)" })),
      ...all.ways
        .filter((w) => w.from.startsWith("route:"))
        .map((w): FlowLink => ({ from: gate, to: w.to, value: w.value, color: colorOf(w.to.slice("cluster:".length)), dashed: w.canary && !w.percent, tone: w.undefined ? "bad" : "ok", mark: w.percent === undefined ? undefined : `${w.percent}%`, tip: <span className="font-medium">{w.canary && !w.percent ? t("graph.canary") : t("graph.share", { percent: w.percent ?? 100 })}</span> })),
      ...all.ways.filter((w) => reached.has(w.from)).map((w): FlowLink => ({ ...w, color: colorOf(w.from.slice("cluster:".length)), tip: <span>{t("graph.balanced")}</span> })),
      ...(to.length === 0 ? [{ from: gate, to: none, value: 0, dashed: true, color: "var(--warning)", tip: <span>{t("graph.noTarget")}</span> }] : []),
    ];
    const steps: { step: Step; title: string; value: ReactNode; missing?: boolean }[] = [
      { step: "match", title: t("graph.request"), value: hosts.map((p) => (p.kind === "host" && p.host !== anyHost ? p.host : t("graph.anyHost"))).join(", ") + ` ${pathOf(spec)} (${methods})` },
      { step: "auth", title: t("routes.auth"), value: auth || t("graph.noAuthNote"), missing: !auth },
      { step: "rateLimits", title: t("routes.rateLimits"), value: limited || t("graph.noLimit") },
      {
        step: "target",
        title: t("routes.target"),
        missing: to.length === 0,
        value: to.length
          ? to.map((p) => {
              const way = all.ways.find((w) => w.to === p.id && w.from.startsWith("route:"))!;
              return (
                <span key={p.id} className="flex flex-col">
                  <span className="font-medium">
                    {p.kind === "cluster" && p.name} {way.percent !== undefined && <span className="text-muted-foreground tabular-nums">{way.percent}%</span>}
                  </span>
                  <span className="text-xs text-muted-foreground">{ends.filter((e) => e.kind === "endpoint" && `cluster:${e.cluster}` === p.id).map((e) => e.kind === "endpoint" && e.address).join(", ")}</span>
                </span>
              );
            })
          : t("graph.noTargetNote"),
      },
    ];
    return { nodes, links, steps };
    // The words of the policies follow the spec.
  }, [spec, others, colors, t]);

  const Edit = ({ step, close }: { step: Step; close?: () => void }) =>
    edit && (
      <Button
        size="sm"
        variant="outline"
        onClick={() => {
          close?.();
          edit(step);
        }}
      >
        <Pencil />
        {t(`graph.edits.${step}`)}
      </Button>
    );

  return (
    <Section flush title={t("graph.way")} description={t(edit ? "graph.wayNote" : "graph.wayView")}>
      <FlowGraph
        toolbar={false}
        label={t("graph.way")}
        columns={[{ title: t("graph.request"), share: 1.2 }, { title: t("graph.policies"), share: 1.15 }, { title: t("nav.pages.clusters"), share: 0.85 }, { title: t("graph.endpoints"), share: 1.1 }]}
        nodes={nodes}
        links={links}
        table={() => (
          <ol className="divide-y">
            {steps.map((s) => (
              <li key={s.step} className="flex items-start justify-between gap-3 px-4 py-3 text-sm sm:px-5">
                <div className="flex min-w-0 flex-col gap-0.5">
                  <span className="text-xs text-muted-foreground">{s.title}</span>
                  <span className={s.missing ? "flex items-center gap-1.5 text-warning" : "[overflow-wrap:anywhere]"}>
                    {s.missing && <TriangleAlert className="size-4 shrink-0" aria-hidden="true" />}
                    {s.value}
                  </span>
                </div>
                {edit && (
                  <Button size="icon-sm" variant="ghost" aria-label={t(`graph.edits.${s.step}`)} onClick={() => edit(s.step)}>
                    <Pencil />
                  </Button>
                )}
              </li>
            ))}
          </ol>
        )}
        detail={(n, close) => {
          const cluster = n.id.startsWith("cluster:") ? n.id.slice("cluster:".length) : n.id.startsWith("endpoint:") ? n.id.slice("endpoint:".length).split("/")[0] : undefined;
          if (n.column === 0)
            return (
              <>
                <Facts items={[[t("graph.address"), <code className="font-mono text-[13px] break-all">{pathOf(spec)}</code>], [t("routes.methods"), strs(spec, "match.methods").join(", ") || t("graph.anyMethod")]]} />
                <Edit step="match" close={close} />
              </>
            );
          if (n.id === "gate")
            return (
              <>
                <Facts items={[[t("routes.callers"), auth || t("graph.noAuthNote")], [t("routes.rateLimits"), limited || t("graph.unlimited")], ...rest.map((p): Fact => [p.label, <span className="break-all">{p.value}</span>])]} />
                <div className="flex flex-wrap gap-2">
                  <Edit step="auth" close={close} />
                  <Edit step="rateLimits" close={close} />
                </div>
              </>
            );
          return (
            <>
              {n.state && <p className={n.tone === "bad" ? "text-destructive" : "text-warning"}>{n.state}</p>}
              <div className="flex flex-wrap gap-2">
                {n.column === 2 && <Edit step="target" close={close} />}
                {cluster && n.tone !== "bad" && (
                  <Button size="sm" variant="outline" nativeButton={false} render={<Link to="/clusters/$name" params={{ name: cluster }} />}>
                    {t("graph.openCluster")}
                    <ArrowRight />
                  </Button>
                )}
              </div>
            </>
          );
        }}
        legend={
          <>
            <FlowKey color="var(--chart-1)" width={5}>
              {t("graph.legendShare")}
            </FlowKey>
            {links.some((l) => l.dashed && l.to !== "none") && (
              <FlowKey dashed color="var(--chart-other)">
                {t("graph.canary")}
              </FlowKey>
            )}
          </>
        }
      />
    </Section>
  );
}
