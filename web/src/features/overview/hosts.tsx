import { EntityIcon } from "@luminyra/console/entity-icon";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { FlowGraph, FlowKey, type FlowLink, type FlowNode } from "@luminyra/console/flow-graph";
import { moreLink } from "@luminyra/console/overview";
import { List, ListItem, Section } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { ArrowRight } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { useAddress } from "@/features/resources/address";
import { clusterColors } from "@/features/resources/route-graph";
import type { Item } from "@/lib/api";
import { resourcesQuery } from "@/lib/queries";
import { strs } from "@/lib/spec";
import { anyHost, topology } from "@/lib/topology";

const none: Item[] = [];
const hostsOf = (route: Item) => (strs(route.spec, "match.hosts").length ? strs(route.spec, "match.hosts") : [anyHost]).map((h) => `host:${h}`);

// Hosts draws which services answer at which address, as many routes as lead
// from one to the other. Its search says which route takes an address.
export function Hosts() {
  const { t } = useTranslation();
  const list = useQuery(resourcesQuery());
  const items = list.data ?? none;
  const graph = useMemo(() => topology(items), [items]);
  const colors = useMemo(() => clusterColors(items), [items]);

  const { nodes, links } = useMemo(() => {
    const routes = new Map(graph.places.flatMap((p) => (p.kind === "route" && p.item.change !== "removed" ? [[p.id, p] as const] : [])));
    const sums = new Map<string, FlowLink>();
    for (const out of graph.ways) {
      if (!routes.has(out.from)) continue;
      for (const into of graph.ways) {
        if (into.to !== out.from) continue;
        const key = `${into.from} ${out.to}`;
        const cluster = out.to.slice("cluster:".length);
        const was = sums.get(key);
        sums.set(key, { from: into.from, to: out.to, value: (was?.value ?? 0) + out.value, color: colors.get(cluster) ?? "var(--chart-other)", tone: out.undefined ? "bad" : "ok" });
      }
    }
    const used = new Set([...sums.values()].flatMap((l) => [l.from, l.to]));
    const nodes = graph.places.flatMap((p): FlowNode[] => {
      if (!used.has(p.id)) return [];
      if (p.kind === "host") return [{ id: p.id, column: 0, label: p.host === anyHost ? t("graph.anyHost") : p.host, sub: t("graph.routes", { count: p.routes }), icon: <EntityIcon kind="host" />, keywords: [...routes.values()].filter((r) => (strs(r.item.spec, "match.hosts")[0] ?? anyHost) === p.host).map((r) => r.item.name).join(" ") }];
      if (p.kind === "cluster") return [{ id: p.id, column: 1, label: p.name, sub: t("graph.routes", { count: p.routes }), icon: <EntityIcon kind="cluster" color={colors.get(p.name)} />, tone: p.item ? "ok" : "bad", state: p.item ? undefined : t("graph.undefined") }];
      return [];
    });
    return { nodes, links: [...sums.values()].map((l) => ({ ...l, tip: <span className="font-medium">{t("graph.routes", { count: Math.max(1, Math.round(l.value)) })}</span> })) };
  }, [graph, colors, t]);

  const matches = useAddress(items, hostsOf);
  if (!list.isPending && !list.error && nodes.length === 0) return null;
  return (
    <Section flush title={t("overview.where")} description={t("overview.whereNote")} action={<Link to="/routes" className={moreLink}>{t("overview.allRoutes")}</Link>}>
      <ErrorAlert error={list.error} className="m-4 w-auto sm:m-5" />
      {list.isPending ? (
        <Skeleton className="m-5 h-64" />
      ) : (
        !list.error && (
          <FlowGraph
            label={t("overview.where")}
            columns={[{ title: t("graph.hosts") }, { title: t("nav.pages.clusters") }]}
            nodes={nodes}
            links={links}
            search={t("graph.search")}
            matches={matches}
            table={(kept) => (
              <List>
                {nodes
                  .filter((n) => n.column === 0 && kept.has(n.id))
                  .map((n) => (
                    <ListItem key={n.id} className="items-start">
                      <span className="flex min-w-0 flex-col gap-0.5">
                        <span className="font-medium [overflow-wrap:anywhere]">{n.label}</span>
                        <span className="text-xs text-muted-foreground">{links.filter((l) => l.from === n.id).map((l) => l.to.slice("cluster:".length)).join(", ")}</span>
                      </span>
                      <span className="shrink-0 text-xs text-muted-foreground">{n.sub}</span>
                    </ListItem>
                  ))}
              </List>
            )}
            detail={(n) => (
              <Button size="sm" variant="outline" className="justify-between" nativeButton={false} render={n.column === 0 ? <Link to="/routes" /> : <Link to="/clusters/$name" params={{ name: n.label }} />}>
                {t(n.column === 0 ? "overview.allRoutes" : "graph.openCluster")}
                <ArrowRight />
              </Button>
            )}
            legend={
              <FlowKey color="var(--chart-1)" width={5}>
                {t("graph.legendWidth")}
              </FlowKey>
            }
          />
        )
      )}
    </Section>
  );
}
