import { useInfiniteQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { DataTable } from "@/components/data-table/data-table";
import { columns } from "@/components/data-table/features";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { When } from "@/components/when";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import { api, type Page, type Revision } from "@/lib/api";
import { shortSHA } from "@/lib/format";

// Revisions pages through every published revision, newest first; the
// active one, which gateways run, is marked.
export function Revisions() {
  const { t } = useTranslation();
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
          <Link to="/revisions/$number" params={{ number: String(r.number) }} className="font-medium text-link tabular-nums hover:underline">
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
    col.display({ id: "author", header: t("revisions.author"), meta: { className: "max-sm:hidden" }, cell: ({ row }) => <span className="text-muted-foreground">{row.original.author}</span> }),
    col.display({ id: "sha", header: "SHA-256", meta: { className: "max-md:hidden" }, cell: ({ row }) => <code className="font-mono text-xs text-muted-foreground">{shortSHA(row.original.sha256)}</code> }),
    col.display({ id: "time", header: t("common.time"), cell: ({ row }) => <When value={row.original.created_at} ago /> }),
  ]);
  return (
    <>
      <PageHeader title={t("nav.pages.revisions")} description={t("revisions.description")} />
      <ErrorAlert error={list.error} className="mb-4" />
      <Card className="py-0">
        <DataTable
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
