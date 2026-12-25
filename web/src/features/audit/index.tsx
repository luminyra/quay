import { DataTable } from "@luminyra/console/data-table/data-table";
import { Filters, PickFilter, RangeFilter, TextFilter } from "@luminyra/console/filters";
import { columns } from "@luminyra/console/lib/table";
import { useFilters } from "@luminyra/console/lib/use-filters";
import { PageHeader } from "@luminyra/console/page-header";
import { Badge } from "@luminyra/console/ui/badge";
import { Card } from "@luminyra/console/ui/card";
import { Hint, When } from "@luminyra/console/when";
import { useInfiniteQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import type { AuditEntry } from "@/lib/api";
import { span } from "@/lib/days";
import { auditKinds, kindPath } from "@/lib/kinds";
import { auditQuery } from "@/lib/queries";

const route = getRouteApi("/audit");

const actionVariant: Record<string, "destructive" | "success" | "warning" | "outline"> = {
  delete: "destructive",
  discard_draft: "destructive",
  forget_node: "destructive",
  publish: "success",
  rollback: "warning",
  reset_draft: "warning",
  import: "warning",
};

const actions = ["create", "update", "delete", "import", "discard_draft", "reset_draft", "publish", "rollback", "forget_node"] as const;
const knownActions = new Set<string>(actions);

// Audit pages through the changes made through the control plane, newest
// first, all of them or those that the filters pick.
export function Audit() {
  const { t } = useTranslation();
  const search = route.useSearch();
  const { set, put, clear, active, key } = useFilters(search);
  const { from, to, ...rest } = search;
  const log = useInfiniteQuery(auditQuery({ ...rest, ...span(from, to) }));
  const col = columns<AuditEntry>();
  const cols = col.columns([
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.at} /> }),
    col.display({ id: "who", header: t("audit.actor"), cell: ({ row }) => <span className="break-words [word-break:keep-all]">{row.original.actor}</span> }),
    col.display({
      id: "action",
      header: t("audit.action"),
      cell: ({ row: { original: e } }) => <Badge variant={actionVariant[e.action] ?? "outline"}>{knownActions.has(e.action) ? t(`audit.actions.${e.action}` as "audit.actions.create") : e.action}</Badge>,
    }),
    col.display({
      id: "target",
      header: t("audit.target"),
      cell: ({ row: { original: e } }) =>
        e.revision ? (
          <Link to="/revisions/$number" params={{ number: String(e.revision) }} className="text-link tabular-nums">
            {t("revisions.title", { number: e.revision })}
          </Link>
        ) : e.kind && e.name ? (
          <span>
            <span className="text-muted-foreground">{t(`kinds.${e.kind}`)} </span>
            {e.action === "delete" || e.kind === "client_policy" ? (
              <span className="font-mono text-[13px]">{e.name}</span>
            ) : (
              <Link to={`${kindPath[e.kind]}/$name`} params={{ name: e.name }} className="font-mono text-[13px] text-link">
                {e.name}
              </Link>
            )}
          </span>
        ) : e.name ? (
          <span className="font-mono text-[13px]">{e.name}</span>
        ) : null,
    }),
    col.display({
      id: "detail",
      header: t("audit.detail"),
      meta: { className: "max-w-md max-md:hidden" },
      cell: ({ row: { original: e } }) =>
        e.detail && Object.keys(e.detail).length > 0 ? (
          <Hint content={<pre className="font-mono text-xs">{JSON.stringify(e.detail, null, 2)}</pre>}>
            <code className="line-clamp-2 font-mono text-xs break-all whitespace-normal text-muted-foreground">{JSON.stringify(e.detail)}</code>
          </Hint>
        ) : null,
    }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.audit")} description={t("audit.description")} />
      <Card className="gap-0 py-0">
        <Filters active={active} onClear={clear}>
          <TextFilter label={t("audit.actor")} value={search.actor} onChange={set("actor")} />
          <PickFilter label={t("audit.action")} value={search.action} items={actions.map((a) => ({ value: a, label: t(`audit.actions.${a}`) }))} onChange={set("action")} />
          <PickFilter label={t("audit.kind")} value={search.kind} items={auditKinds.map((k) => ({ value: k, label: t(`kinds.${k}`) }))} onChange={set("kind")} />
          <TextFilter label={t("audit.name")} value={search.name} onChange={set("name")} />
          <RangeFilter label={t("filters.dates")} from={from} to={to} onChange={(from, to) => put({ from, to })} />
        </Filters>
        <DataTable
          error={log.error}
          key={key}
          columns={cols}
          rowId={(e) => String(e.id)}
          loading={log.isPending}
          empty={active ? t("common.noMatches") : t("audit.empty")}
          pageSize={50}
          cursor={{ pages: log.data?.pages.map((p) => p.items ?? []) ?? [], hasMore: log.hasNextPage, loading: log.isFetchingNextPage, load: log.fetchNextPage }}
        />
      </Card>
    </>
  );
}
