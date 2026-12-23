import { DataTable } from "@luminyra/console/data-table/data-table";
import { columns } from "@luminyra/console/lib/table";
import { PageHeader } from "@luminyra/console/page-header";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { When } from "@luminyra/console/when";
import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { History } from "lucide-react";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";
import { api, type Page, type Revision } from "@/lib/api";
import { shortSHA } from "@/lib/format";

import { RollbackDialog } from "./rollback-dialog";

// Revisions pages through every published revision, newest first; the
// active one, which gateways run, is marked.
export function Revisions() {
  const { t } = useTranslation();
  const { can } = useSession();
  const list = useInfiniteQuery({
    queryKey: ["revisions"],
    queryFn: ({ pageParam }) => api.get<Page<Revision> & { active: number }>("/v1/revisions", { limit: 50, before: pageParam || undefined }),
    initialPageParam: 0,
    getNextPageParam: (page) => page.next ?? undefined,
  });
  const active = list.data?.pages[0]?.active ?? 0;
  const col = columns<Revision>();
  const cols = col.columns([
    col.display({
      id: "number",
      header: t("revisions.number"),
      cell: ({ row: { original: r } }) => (
        <span className="flex items-center gap-2">
          <Link to="/revisions/$number" params={{ number: String(r.number) }} className="font-medium text-link tabular-nums">
            #{r.number}
          </Link>
          {r.number === active && <Badge variant="success">{t("revisions.active")}</Badge>}
        </span>
      ),
    }),
    col.display({
      id: "message",
      header: t("revisions.message"),
      meta: { className: "min-w-48" },
      cell: ({ row: { original: r } }) => (
        <span className="flex flex-col">
          <span className="break-words">{r.message}</span>
          {r.restored_from ? <span className="text-xs text-muted-foreground">{t("revisions.restoredFrom", { number: r.restored_from })}</span> : null}
        </span>
      ),
    }),
    col.display({ id: "author", header: t("revisions.author"), meta: { className: "max-sm:hidden" }, cell: ({ row }) => <span className="whitespace-nowrap text-muted-foreground">{row.original.author}</span> }),
    col.display({ id: "sha", header: "SHA-256", meta: { className: "max-md:hidden" }, cell: ({ row }) => <code className="font-mono text-xs text-muted-foreground">{shortSHA(row.original.sha256)}</code> }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.created_at} ago /> }),
    ...(can("publisher")
      ? [
          col.display({
            id: "actions",
            header: () => <span className="sr-only">{t("revisions.rollback")}</span>,
            meta: { align: "right" },
            cell: ({ row: { original: r } }) =>
              active > 0 &&
              r.number !== active && (
                <RollbackDialog
                  number={r.number}
                  active={active}
                  trigger={
                    <Button size="sm" variant="outline" aria-label={t("revisions.rollbackTo", { number: r.number })}>
                      <History />
                      {t("revisions.rollback")}
                    </Button>
                  }
                />
              ),
          }),
        ]
      : []),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.revisions")} description={t("revisions.description")} />
      <Card className="py-0">
        <DataTable
          error={list.error}
          columns={cols}
          rowId={(r) => String(r.number)}
          loading={list.isPending}
          empty={t("revisions.empty")}
          pageSize={50}
          cursor={{ pages: list.data?.pages.map((p) => p.items ?? []) ?? [], hasMore: list.hasNextPage, loading: list.isFetchingNextPage, load: list.fetchNextPage }}
        />
      </Card>
    </>
  );
}
