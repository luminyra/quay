import { TitleCell } from "@luminyra/console/cells";
import { DataTableColumnHeader } from "@luminyra/console/data-table/column-header";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { RowMenu } from "@luminyra/console/row-menu";
import { Figure, Figures } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Spinner } from "@luminyra/console/ui/spinner";
import { When } from "@luminyra/console/when";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { FileDiff, Plus, Trash2, Undo2, Unplug } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ChangeBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import { api, enc, type Item, type Kind } from "@/lib/api";
import { kindIcon, kindKey, kindPath, newName } from "@/lib/kinds";
import { resourcesQuery } from "@/lib/queries";
import { objs, strs } from "@/lib/spec";
import { targets } from "@/lib/topology";

import { summary } from "./summary";

// named are the clusters or providers that a route sends to or asks.
const named = (kind: Kind, spec: Item["spec"]) => (kind === "provider" ? strs(spec, "plugins.auth.providers") : [...targets(spec).map((x) => x.cluster), ...objs(spec, "canary").map((x) => String(x.cluster ?? ""))]);

function ResourceList({ kind }: { kind: Kind }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const list = useQuery(resourcesQuery(kind));
  const routes = useQuery(resourcesQuery("route"));
  const navigate = useNavigate();
  const key = kindKey[kind];
  // users are the routes of the draft that name a cluster or a provider.
  const users = (name: string) => (routes.data ?? []).filter((r) => r.change !== "removed" && named(kind, r.spec).includes(name)).map((r) => r.name);
  const kept = (list.data ?? []).filter((r) => r.change !== "removed");
  const idle = kept.filter((r) => users(r.name).length === 0).length;
  const changed = (list.data ?? []).filter((r) => r.change).length;
  const col = columns<Item>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("common.name")} />,
      cell: ({ row: { original: r } }) =>
        r.change === "removed" ? (
          <TitleCell icon={kindIcon[kind]} title={<span className="font-mono text-[13px] text-muted-foreground line-through">{r.name}</span>} />
        ) : (
          <TitleCell
            icon={kindIcon[kind]}
            title={
              <Link to={`${kindPath[kind]}/$name`} params={{ name: r.name }} className="font-mono text-[13px] text-link">
                {r.name}
              </Link>
            }
          />
        ),
    }),
    col.accessor((r) => summary(r), {
      id: "summary",
      header: t(`${key}.summary`),
      cell: ({ getValue }) => <span className="font-mono text-xs [overflow-wrap:anywhere] text-muted-foreground">{getValue()}</span>,
    }),
    col.accessor((r) => users(r.name).length, {
      id: "users",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.usedBy")} />,
      cell: ({ row: { original: r } }) => {
        const names = users(r.name);
        if (!routes.data) return <span className="text-muted-foreground">—</span>;
        return names.length ? <span title={names.join(", ")} className="whitespace-nowrap tabular-nums">{t("resources.routes", { count: names.length })}</span> : <span className="text-muted-foreground">{t("resources.unused")}</span>;
      },
    }),
    col.accessor((r) => r.change ?? "", {
      id: "change",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.change")} />,
      meta: { aside: true },
      cell: ({ row: { original: r } }) => <ChangeBadge change={r.change} />,
    }),
    col.accessor((r) => r.updated_at ?? "", {
      id: "updated",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.updated")} />,
      meta: { className: "max-sm:hidden" },
      cell: ({ row: { original: r } }) =>
        r.change !== "removed" && (
          <span className="flex flex-col text-xs">
            <When value={r.updated_at} ago />
            <span className="truncate text-muted-foreground">{r.updated_by}</span>
          </span>
        ),
    }),
    ...(can("editor")
      ? [
          col.display({
            id: "actions",
            header: "",
            meta: { align: "right" },
            cell: ({ row: { original: r } }) =>
              r.change === "removed" ? (
                <Restore item={r} />
              ) : (
                <RowMenu
                  name={r.name}
                  onEdit={() => void navigate({ to: `${kindPath[kind]}/$name`, params: { name: r.name } })}
                  danger={{ label: t("common.delete"), icon: <Trash2 />, confirm: t("resources.deleteConfirm", { name: r.name }), onSelect: () => api.del(`/v1/resources/${r.kind}/${enc(r.name)}`, { version: r.version }) }}
                />
              ),
          }),
        ]
      : []),
  ]);
  return (
    <>
      <PageHeader
        title={t(`nav.pages.${key}`)}
        description={t(`${key}.description`)}
        actions={
          can("editor") && (
            <Button nativeButton={false} render={<Link to={`${kindPath[kind]}/$name`} params={{ name: newName }} />}>
              <Plus data-icon="inline-start" />
              {t(`${key}.add`)}
            </Button>
          )
        }
      />
      <Figures className="mb-5" columns={3}>
        <Figure icon={kindIcon[kind]} label={t(`nav.pages.${key}`)} loading={list.isPending} value={list.data ? kept.length : "—"} />
        <Figure icon={Unplug} label={t("resources.idle")} loading={list.isPending || routes.isPending} value={list.data && routes.data ? idle : "—"} sub={list.data && routes.data && t(idle ? "resources.idleSome" : "resources.idleNone")} />
        <Figure icon={FileDiff} label={t("resources.change")} loading={list.isPending} value={list.data ? changed : "—"} sub={list.data && t(changed ? "resources.toPublish" : "resources.asPublished")} />
      </Figures>
      <Card className="py-0">
        <DataTable error={list.error} columns={cols} rowId={(r) => `${r.name}/${r.change ?? ""}`} data={list.data} loading={list.isPending} search={t("common.search")} empty={t(`${key}.empty`)} />
      </Card>
    </>
  );
}

// Restore puts back what the draft removed.
export function Restore({ item: r }: { item: Item }) {
  const { t } = useTranslation();
  const restore = useMutation({
    mutationFn: () => api.put(`/v1/resources/${r.kind}/${enc(r.name)}`, { spec: r.spec, version: 0 }),
    onSuccess: () => toast.success(t("resources.restored", { name: r.name })),
  });
  return (
    <Button size="xs" variant="outline" disabled={restore.isPending} onClick={() => restore.mutate()}>
      {restore.isPending ? <Spinner /> : <Undo2 />}
      {t("resources.restore")}
    </Button>
  );
}

export function ClustersList() {
  return <ResourceList kind="cluster" />;
}

export function ProvidersList() {
  return <ResourceList kind="provider" />;
}
