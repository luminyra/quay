import { TitleCell } from "@luminyra/console/cells";
import { DataTableColumnHeader } from "@luminyra/console/data-table/column-header";
import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { RowMenu } from "@luminyra/console/row-menu";
import { Figure, Figures } from "@luminyra/console/section";
import { Card } from "@luminyra/console/ui/card";
import { Hint, When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { CircleCheck, Clock, Radio, Trash2, Unplug } from "lucide-react";
import { useTranslation } from "react-i18next";

import { StateBadge } from "@/components/badges";
import { useSession } from "@/context/session";
import { api, enc, type GatewayNode, type NodeState, nodeStates } from "@/lib/api";
import { nodesQuery } from "@/lib/queries";

// Gateways lists the quay gateways that ask the control plane for their
// configuration, and how each stands with the active revision.
export function Gateways() {
  const { t } = useTranslation();
  const { can } = useSession();
  const nodes = useQuery(nodesQuery);
  const active = nodes.data?.active ?? 0;
  const all = nodes.data?.items ?? [];
  const of = (state: NodeState) => all.filter((n) => n.state === state).length;
  const col = columns<GatewayNode>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("common.name")} />,
      cell: ({ row: { original: n } }) => (
        <TitleCell icon={Radio} title={<span className="font-mono text-[13px]">{n.name}</span>} sub={<span className="font-mono">{n.address}</span>} />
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
              <RowMenu name={n.name} danger={{ label: t("gateways.forgetLabel"), icon: <Trash2 />, confirm: t("gateways.forgetConfirm", { name: n.name }), confirmLabel: t("gateways.forgetLabel"), onSelect: () => api.del(`/v1/nodes/${enc(n.name)}`) }} />
            ),
          }),
        ]
      : []),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.gateways")} description={active ? t("gateways.description", { number: active }) : t("gateways.descriptionNone")} />
      {all.length > 0 && (
        <Figures className="mb-5">
          <Figure icon={Radio} label={t("nav.pages.gateways")} value={all.length} sub={active ? t("gateways.follow", { number: active }) : undefined} />
          <Figure icon={CircleCheck} label={t("gateways.states.current")} value={`${of("current")} / ${all.length}`} />
          <Figure icon={Clock} label={t("gateways.states.behind")} value={of("behind") ? <span className="text-warning">{of("behind")}</span> : 0} />
          <Figure icon={Unplug} label={t("gateways.away")} value={of("failing") + of("offline")} tone={of("failing") ? "alert" : undefined} sub={t("gateways.awayNote", { failing: of("failing"), offline: of("offline") })} />
        </Figures>
      )}
      <Card className="py-0">
        <DataTable error={nodes.error} columns={cols} rowId={(n) => n.name} data={nodes.data?.items} loading={nodes.isPending} search={t("common.search")} empty={t("gateways.empty")} sorting={[{ id: "name", desc: false }]} />
      </Card>
    </>
  );
}
