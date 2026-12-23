import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { DataTableColumnHeader } from "@luminyra/console/data-table/column-header";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Hint, When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";

import { StateBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import { api, enc, type GatewayNode, nodeStates } from "@/lib/api";
import { nodesQuery } from "@/lib/queries";

// Gateways lists the quay gateways that ask the control plane for their
// configuration, and how each stands with the active revision.
export function Gateways() {
  const { t } = useTranslation();
  const { can } = useSession();
  const nodes = useQuery(nodesQuery);
  const active = nodes.data?.active ?? 0;
  const col = columns<GatewayNode>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("common.name")} />,
      cell: ({ row: { original: n } }) => (
        <span className="flex flex-col">
          <span className="font-mono text-[13px] font-medium">{n.name}</span>
          <span className="font-mono text-xs text-muted-foreground">{n.address}</span>
        </span>
      ),
    }),
    col.accessor((n) => nodeStates.indexOf(n.state), {
      id: "state",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("gateways.state")} />,
      meta: { aside: true },
      cell: ({ row: { original: n } }) => <StateBadge state={n.state} />,
    }),
    col.accessor("revision", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("gateways.revision")} />,
      cell: ({ row: { original: n } }) =>
        n.revision ? (
          <span className="flex flex-col">
            <Link to="/revisions/$number" params={{ number: String(n.revision) }} className="text-link tabular-nums">
              #{n.revision}
            </Link>
            {n.rejected_revision ? <span className="text-xs text-destructive">{t("gateways.rejected", { number: n.rejected_revision })}</span> : null}
          </span>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    }),
    col.accessor("quay_version", { header: t("gateways.version"), meta: { className: "max-md:hidden" }, cell: ({ getValue }) => <code className="font-mono text-xs text-muted-foreground">{getValue() || "—"}</code> }),
    col.accessor("seen_at", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("gateways.seen")} />,
      cell: ({ row: { original: n } }) => (
        <span className="flex flex-col text-xs">
          <When value={n.seen_at} ago />
          {n.started_at && <span className="text-muted-foreground max-sm:hidden">{t("gateways.started")} <When value={n.started_at} ago /></span>}
        </span>
      ),
    }),
    col.accessor((n) => n.error ?? "", {
      id: "error",
      header: t("gateways.error"),
      meta: { className: "max-w-72" },
      cell: ({ getValue }) =>
        getValue() ? (
          <Hint content={getValue()}>
            <span className="line-clamp-2 text-xs break-all text-destructive">{getValue()}</span>
          </Hint>
        ) : (
          <span className="text-muted-foreground">—</span>
        ),
    }),
    ...(can("publisher")
      ? [
          col.display({
            id: "actions",
            header: "",
            meta: { align: "right" },
            cell: ({ row: { original: n } }) => (
              <ConfirmDialog
                trigger={
                  <Button size="icon-sm" variant="ghost" aria-label={t("gateways.forget", { name: n.name })}>
                    <Trash2 />
                  </Button>
                }
                description={t("gateways.forgetConfirm", { name: n.name })}
                confirmLabel={t("gateways.forgetLabel")}
                onConfirm={() => api.del(`/v1/nodes/${enc(n.name)}`)}
              />
            ),
          }),
        ]
      : []),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.gateways")} description={active ? t("gateways.description", { number: active }) : t("gateways.descriptionNone")} />
      <Card className="py-0">
        <DataTable error={nodes.error} columns={cols} rowId={(n) => n.name} data={nodes.data?.items} loading={nodes.isPending} search={t("common.search")} empty={t("gateways.empty")} sorting={[{ id: "name", desc: false }]} />
      </Card>
    </>
  );
}
