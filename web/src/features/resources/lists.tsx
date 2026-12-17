import { useMutation, useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Plus, Undo2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ChangeBadge } from "@/components/badges";
import { DataTableColumnHeader } from "@/components/data-table/column-header";
import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { When } from "@/components/when";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Spinner } from "@/components/ui/spinner";
import { useSession } from "@/context/session";
import { api, enc, type Item, type Kind } from "@/lib/api";
import { kindKey, kindPath, newName } from "@/lib/kinds";
import { resourcesQuery } from "@/lib/queries";
import { get, objs, str, strs } from "@/lib/spec";

import { providerKind } from "./provider-form";

// summary is a line about what a resource does, for its row.
function summary(r: Item): string {
  const s = r.spec;
  if (r.kind === "route") {
    const match = str(s, "match.prefix") ? `${str(s, "match.prefix")}*` : str(s, "match.path") || "/*";
    const hosts = strs(s, "match.hosts");
    const methods = strs(s, "match.methods");
    const to = str(s, "cluster") || objs(s, "split").map((x) => `${x.cluster}:${x.weight ?? ""}`).join(" ");
    return [methods.join(","), hosts.length ? `${hosts.join(",")}${match}` : match, "→", to].filter(Boolean).join(" ");
  }
  if (r.kind === "cluster") {
    const protocol = str(s, "protocol") || "http1";
    const discovery = get(s, "discovery");
    const where = discovery ? `${str(s, "discovery.discoverer")}:${str(s, "discovery.service")}` : objs(s, "endpoints").map((e) => String(e.address)).join(", ");
    return `${protocol} · ${where}`;
  }
  return providerKind(s) ?? "";
}

function ResourceList({ kind }: { kind: Kind }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const list = useQuery(resourcesQuery(kind));
  const restore = useMutation({
    mutationFn: (r: Item) => api.put(`/v1/resources/${kind}/${enc(r.name)}`, { spec: r.spec, version: 0 }),
    onSuccess: (_, r) => toast.success(t("resources.restored", { name: r.name })),
  });
  const key = kindKey[kind];
  const col = columns<Item>();
  const cols = col.columns([
    col.accessor("name", {
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("common.name")} />,
      cell: ({ row: { original: r } }) =>
        r.change === "removed" ? (
          <span className="font-mono text-[13px] text-muted-foreground line-through">{r.name}</span>
        ) : (
          <Link to={`${kindPath[kind]}/$name`} params={{ name: r.name }} className="font-mono text-[13px] font-medium text-link hover:underline">
            {r.name}
          </Link>
        ),
    }),
    col.accessor((r) => summary(r), {
      id: "summary",
      header: t(`${key}.summary`),
      cell: ({ getValue }) => <span className="font-mono text-xs break-all text-muted-foreground">{getValue()}</span>,
    }),
    col.accessor((r) => r.change ?? "", {
      id: "change",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.change")} />,
      cell: ({ row: { original: r } }) => <ChangeBadge change={r.change} />,
    }),
    col.accessor((r) => r.updated_at ?? "", {
      id: "updated",
      header: ({ column }) => <DataTableColumnHeader column={column} title={t("resources.updated")} />,
      meta: { className: "max-sm:hidden" },
      cell: ({ row: { original: r } }) =>
        r.change === "removed" ? (
          can("editor") && (
            <Button size="xs" variant="outline" disabled={restore.isPending} onClick={() => restore.mutate(r)}>
              {restore.isPending && restore.variables?.name === r.name ? <Spinner /> : <Undo2 />}
              {t("resources.restore")}
            </Button>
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
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="py-0">
        <DataTable columns={cols} rowId={(r) => `${r.name}/${r.change ?? ""}`} data={list.data} loading={list.isPending} search={t("common.search")} empty={t(`${key}.empty`)} />
      </Card>
    </>
  );
}

export function RoutesList() {
  return <ResourceList kind="route" />;
}

export function ClustersList() {
  return <ResourceList kind="cluster" />;
}

export function ProvidersList() {
  return <ResourceList kind="provider" />;
}
