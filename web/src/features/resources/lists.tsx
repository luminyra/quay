import { DataTableColumnHeader } from "@luminyra/console/data-table/column-header";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Spinner } from "@luminyra/console/ui/spinner";
import { When } from "@luminyra/console/when";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ChangeBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import { api, enc, type Item, type Kind } from "@/lib/api";
import { kindKey, kindPath, newName } from "@/lib/kinds";
import { resourcesQuery } from "@/lib/queries";

import { summary } from "./summary";

function ResourceList({ kind }: { kind: Kind }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const list = useQuery(resourcesQuery(kind));
  const key = kindKey[kind];
  const col = columns<Item>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("common.name")} />,
      cell: ({ row: { original: r } }) =>
        r.change === "removed" ? (
          <span className="font-mono text-[13px] text-muted-foreground line-through">{r.name}</span>
        ) : (
          <Link to={`${kindPath[kind]}/$name`} params={{ name: r.name }} className="font-mono text-[13px] font-medium text-link">
            {r.name}
          </Link>
        ),
    }),
    col.accessor((r) => summary(r), {
      id: "summary",
      header: t(`${key}.summary`),
      cell: ({ getValue }) => <span className="font-mono text-xs [overflow-wrap:anywhere] text-muted-foreground">{getValue()}</span>,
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
        r.change === "removed" ? (
          can("editor") && (
            <Restore item={r} />
          )
        ) : (
          <span className="flex flex-col text-xs">
            <When value={r.updated_at} ago />
            <span className="truncate text-muted-foreground">{r.updated_by}</span>
          </span>
        ),
    }),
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
