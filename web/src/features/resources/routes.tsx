import { DataTableColumnHeader } from "@luminyra/console/data-table/column-header";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { FlowEmpty } from "@luminyra/console/flow-empty";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Gauge, LockKeyhole, LockKeyholeOpen, Plus } from "lucide-react";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";

import { ChangeBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import type { Item } from "@/lib/api";
import { newName } from "@/lib/kinds";
import { pathOf } from "@/lib/match";
import { draftQuery, resourcesQuery } from "@/lib/queries";
import { get, strs } from "@/lib/spec";
import { targets } from "@/lib/topology";

import { Restore } from "./lists";
import { useLimits } from "./policies";
import { clusterColors, RouteGraph } from "./route-graph";

// RoutesPage shows where every address goes, as a flow and as a table.
export function RoutesPage() {
  const { t } = useTranslation();
  const { can } = useSession();
  const list = useQuery(resourcesQuery());
  const draft = useQuery(draftQuery);
  const items = list.data;
  const routes = items?.filter((i) => i.kind === "route");
  const problems = useMemo(() => draft.data?.problems ?? [], [draft.data]);
  return (
    <>
      <PageHeader
        title={t("nav.pages.routes")}
        description={t("routes.description")}
        actions={
          can("editor") && (
            <Button nativeButton={false} render={<Link to="/routes/$name" params={{ name: newName }} />}>
              <Plus data-icon="inline-start" />
              {t("routes.add")}
            </Button>
          )
        }
      />
      <ErrorAlert error={list.error} className="mb-5" />
      {list.isPending ? (
        <Skeleton className="h-[36rem] w-full rounded-xl" />
      ) : (
        items &&
        routes && (
          <Card className="gap-0 overflow-hidden py-0">
            {routes.length ? <RouteGraph items={items} problems={problems} editable={can("editor")} table={(kept) => <RouteTable routes={routes.filter((r) => kept.has(`route:${r.name}`))} items={items} />} /> : <NoRoutes clusters={items.some((i) => i.kind === "cluster")} editable={can("editor")} />}
          </Card>
        )
      )}
    </>
  );
}

// NoRoutes draws what will be here, with the step that comes first: a route
// needs a cluster to send to.
function NoRoutes({ clusters, editable }: { clusters: boolean; editable: boolean }) {
  const { t } = useTranslation();
  return (
    <FlowEmpty
      columns={[
        { title: t("graph.hosts"), kind: "host" },
        { title: t("nav.pages.routes"), kind: "route" },
        { title: t("nav.pages.clusters"), kind: "cluster" },
        { title: t("graph.endpoints"), kind: "endpoint" },
      ]}
      action={
        editable && (
          <Button size="sm" nativeButton={false} render={<Link to={clusters ? "/routes/$name" : "/clusters/$name"} params={{ name: newName }} />}>
            <Plus />
            {t(clusters ? "routes.add" : "clusters.add")}
          </Button>
        )
      }
    >
      {t(clusters ? "graph.emptyRoutes" : "graph.emptyClusters")}
    </FlowEmpty>
  );
}

// RouteTable is the same as rows, a route each.
export function RouteTable({ routes, items }: { routes: Item[]; items: Item[] }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const limits = useLimits();
  const colors = useMemo(() => clusterColors(items), [items]);
  const col = columns<Item>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("kinds.route")} />,
      cell: ({ row: { original: r } }) => (
        <span className="flex min-w-0 flex-col">
          {r.change === "removed" ? (
            <span className="text-muted-foreground line-through">{r.name}</span>
          ) : (
            <Link to="/routes/$name" params={{ name: r.name }} className="font-medium text-link">
              {r.name}
            </Link>
          )}
        </span>
      ),
    }),
    col.accessor((r) => `${strs(r.spec, "match.hosts").join(", ")}${pathOf(r.spec)}`, {
      id: "address",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("graph.address")} />,
      cell: ({ row: { original: r } }) => (
        <span className="flex min-w-0 flex-col leading-snug">
          <code className="font-mono text-[13px] [overflow-wrap:anywhere]">{pathOf(r.spec)}</code>
          <span className="text-xs text-muted-foreground">{[strs(r.spec, "match.hosts").join(", ") || t("graph.anyHost"), strs(r.spec, "match.methods").join(" ")].filter(Boolean).join("  ")}</span>
        </span>
      ),
    }),
    col.display({
      id: "policies",
      header: t("graph.policies"),
      cell: ({ row: { original: r } }) => {
        const open = get(r.spec, "plugins.auth.public") === true;
        const Lock = open ? LockKeyholeOpen : LockKeyhole;
        return (
          <span className="flex flex-col gap-0.5 text-xs [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-muted-foreground [&>span]:flex [&>span]:items-center [&>span]:gap-1.5">
            <span>
              <Lock aria-hidden="true" />
              {open ? t("routes.public") : strs(r.spec, "plugins.auth.providers").join(", ")}
            </span>
            {limits(r.spec) && (
              <span>
                <Gauge aria-hidden="true" />
                {limits(r.spec)}
              </span>
            )}
          </span>
        );
      },
    }),
    col.accessor((r) => targets(r.spec).map((x) => x.cluster).join(), {
      id: "cluster",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("routes.target")} />,
      cell: ({ row: { original: r } }) => {
        return (
          <span className="flex flex-col gap-0.5">
            {targets(r.spec).map((x) => (
              <span key={x.cluster} className="flex items-center gap-2">
                <span className="size-2.5 shrink-0 rounded-[3px] bg-(--dot)" style={{ "--dot": colors.get(x.cluster) ?? "var(--destructive)" } as React.CSSProperties} aria-hidden="true" />
                {x.cluster}
                {x.percent !== undefined && <span className="text-xs text-muted-foreground tabular-nums">{x.percent}%</span>}
              </span>
            ))}
          </span>
        );
      },
    }),
    col.accessor((r) => r.change ?? "", {
      id: "change",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.change")} />,
      meta: { aside: true },
      cell: ({ row: { original: r } }) => (
        <span className="flex items-center gap-2">
          <ChangeBadge change={r.change} />
          {r.change === "removed" && can("editor") && <Restore item={r} />}
        </span>
      ),
    }),
  ]);
  return <DataTable columns={cols} rowId={(r) => `${r.name}/${r.change ?? ""}`} data={routes} empty={t("routes.empty")} pageSize={50} />;
}
