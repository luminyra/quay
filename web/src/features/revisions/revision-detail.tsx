import { ErrorAlert } from "@luminyra/console/error-alert";
import { DetailError, DetailHeader, DetailHeaderSkeleton } from "@luminyra/console/detail-header";
import { Section } from "@luminyra/console/section";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@luminyra/console/ui/tabs";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { Download, History } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { CodeBlock, DiffView } from "@/components/diff-view";
import { ChangeFlow } from "@/features/changes/change-flow";
import { ChangeList } from "@/features/changes/change-list";
import { useSession } from "@/context/session";
import { api, type RevisionDiff } from "@/lib/api";
import type { Named } from "@/lib/changes";
import { download } from "@/lib/download";
import { shortSHA } from "@/lib/format";
import { overviewQuery, revisionQuery } from "@/lib/queries";

import { RollbackDialog } from "./rollback-dialog";

const page = getRouteApi("/revisions/$number");
const none: Named[] = [];

// RevisionDetail shows one revision: what it changed against the one
// before, and its whole document as gateways receive it. A publisher can
// roll back to it, which publishes it again as a new revision.
export function RevisionDetail() {
  const { t } = useTranslation();
  const { can } = useSession();
  const { number } = page.useParams();
  const n = Number(number);
  const rev = useQuery(revisionQuery(n));
  const diff = useQuery({ queryKey: ["revision-diff", n], queryFn: () => api.get<RevisionDiff>(`/v1/revisions/${n}/diff`), staleTime: Infinity });
  const against = useQuery({ ...revisionQuery(diff.data?.against ?? 0), enabled: !!diff.data?.against });
  const overview = useQuery(overviewQuery);
  const [tab, setTab] = useState<"changes" | "document">("changes");
  const r = rev.data;
  const is = r?.resources ?? none;
  const was = against.data?.resources ?? none;
  // Without what it was, everything would look new.
  const ready = !!r && !!diff.data && (!diff.data.against || !!against.data);
  const isActive = overview.data?.active?.number === n;
  if (rev.isError) return <DetailError name={t("revisions.title", { number: n })} error={rev.error} />;
  return (
    <>
      {r ? (
        <DetailHeader
          name={t("revisions.title", { number: n })}
          icon={History}
          label={t("revisions.title", { number: n })}
          status={isActive && <Badge variant="success">{t("revisions.active")}</Badge>}
          description={<span className="text-foreground">{r.message}</span>}
          actions={
            <>
              <Button variant="outline" onClick={() => download(r.document ?? "", `quay-revision-${n}.toml`)}>
                <Download data-icon="inline-start" />
                {t("revisions.download")}
              </Button>
              {can("publisher") && !isActive && overview.data?.active && (
                <RollbackDialog
                  number={n}
                  active={overview.data.active.number}
                  trigger={
                    <Button variant="outline">
                      <History data-icon="inline-start" />
                      {t("revisions.rollback")}
                    </Button>
                  }
                />
              )}
            </>
          }
          facts={[
            [t("revisions.author"), r.author],
            [t("common.time"), <When key="time" value={r.created_at} />],
            ["SHA-256", <code key="sha" className="font-mono text-[13px]">{shortSHA(r.sha256)}</code>],
          ]}
          note={
            r.restored_from ? (
              <Link to="/revisions/$number" params={{ number: String(r.restored_from) }} className="text-link">
                {t("revisions.restoredFrom", { number: r.restored_from })}
              </Link>
            ) : undefined
          }
        />
      ) : (
        <DetailHeaderSkeleton name={t("revisions.title", { number: n })} />
      )}
      <ErrorAlert error={diff.error} className="mb-4" />
      <Tabs value={tab} onValueChange={(v) => setTab(v as "changes" | "document")} className="mb-6">
        <TabsList>
          <TabsTrigger value="changes">{t("revisions.changes")}</TabsTrigger>
          <TabsTrigger value="document">{t("revisions.document")}</TabsTrigger>
        </TabsList>
      </Tabs>
      {tab === "changes" ? (
        diff.isPending ? (
          <Skeleton className="h-80 w-full" />
        ) : (
          diff.data && (
            <div className="flex flex-col gap-5">
              {ready && <ChangeFlow was={was} is={is} changes={diff.data.changes} title={t("draft.flow")} description={t("revisions.flowNote")} linked={isActive} />}
              <Section flush title={diff.data.against ? t("revisions.against", { number: diff.data.against }) : t("revisions.first")}>
                {diff.data.changes.length === 0 ? (
                  <p className="px-6 pb-6 text-sm text-muted-foreground">{t("revisions.noChanges")}</p>
                ) : (
                  <ChangeList was={was} is={is} changes={diff.data.changes} linked={isActive} />
                )}
              </Section>
              {diff.data.diff && (
                <Section flush title={t("draft.diff")}>
                  <DiffView diff={diff.data.diff} />
                </Section>
              )}
            </div>
          )
        )
      ) : rev.isPending ? (
        <Skeleton className="h-80 w-full" />
      ) : (
        <Card className="overflow-hidden py-2">
          <CodeBlock text={r?.document || "\n"} label={t("revisions.document")} />
        </Card>
      )}
    </>
  );
}
