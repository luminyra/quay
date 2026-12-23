import { zodResolver } from "@hookform/resolvers/zod";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { FormDialog } from "@luminyra/console/form-dialog";
import { FormField } from "@luminyra/console/form-field";
import { IdTicket, IdTicketSkeleton } from "@luminyra/console/id-ticket";
import { PageHeader } from "@luminyra/console/page-header";
import { Section } from "@luminyra/console/section";
import { Alert, AlertDescription } from "@luminyra/console/ui/alert";
import { Badge } from "@luminyra/console/ui/badge";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Checkbox } from "@luminyra/console/ui/checkbox";
import { Field, FieldLabel } from "@luminyra/console/ui/field";
import { Input } from "@luminyra/console/ui/input";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@luminyra/console/ui/tabs";
import { When } from "@luminyra/console/when";
import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link, useNavigate } from "@tanstack/react-router";
import { Download, History } from "lucide-react";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";

import { ChangeBadge } from "@/components/badges";
import { CodeBlock, DiffView } from "@/components/diff-view";
import { useSession } from "@/context/session";
import { api, ApiError, type Revision, type RevisionDiff } from "@/lib/api";
import { download } from "@/lib/download";
import { shortSHA } from "@/lib/format";
import { draftQuery, overviewQuery } from "@/lib/queries";

const page = getRouteApi("/revisions/$number");

// RevisionDetail shows one revision: what it changed against the one
// before, and its whole document as gateways receive it. A publisher can
// roll back to it, which publishes it again as a new revision.
export function RevisionDetail() {
  const { t } = useTranslation();
  const { can } = useSession();
  const { number } = page.useParams();
  const n = Number(number);
  const rev = useQuery({ queryKey: ["revision", n], queryFn: () => api.get<Revision>(`/v1/revisions/${n}`), staleTime: Infinity });
  const diff = useQuery({ queryKey: ["revision-diff", n], queryFn: () => api.get<RevisionDiff>(`/v1/revisions/${n}/diff`), staleTime: Infinity });
  const overview = useQuery(overviewQuery);
  const [tab, setTab] = useState<"changes" | "document">("changes");
  const r = rev.data;
  const isActive = overview.data?.active?.number === n;
  return (
    <>
      {r ? (
        <IdTicket
          name={t("revisions.title", { number: n })}
          mark={<span className="text-3xl font-bold font-stretch-semi-condensed tabular-nums">#{n}</span>}
          label={t("revisions.title", { number: n })}
          status={isActive && <Badge variant="success">{t("revisions.active")}</Badge>}
          description={<span className="text-foreground">{r.message}</span>}
          actions={
            <>
              <Button variant="outline" onClick={() => download(r.document ?? "", `quay-revision-${n}.toml`)}>
                <Download data-icon="inline-start" />
                {t("revisions.download")}
              </Button>
              {can("publisher") && !isActive && overview.data && <RollbackDialog number={n} />}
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
      ) : rev.isPending ? (
        <IdTicketSkeleton />
      ) : (
        <PageHeader title={t("revisions.title", { number: n })} />
      )}
      <ErrorAlert error={rev.error ?? diff.error} className="mb-4" />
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
            <div className="flex flex-col gap-6">
              <Section flush title={diff.data.against ? t("revisions.against", { number: diff.data.against }) : t("revisions.first")}>
                {diff.data.changes.length === 0 ? (
                  <p className="px-6 pb-6 text-sm text-muted-foreground">{t("revisions.noChanges")}</p>
                ) : (
                    <ul className="divide-y border-t">
                      {diff.data.changes.map((c) => (
                        <li key={`${c.kind}/${c.name}`} className="flex items-center gap-3 px-4 py-3 sm:px-6">
                          <span className="w-20 shrink-0 text-sm text-muted-foreground">{t(`kinds.${c.kind}`)}</span>
                          <span className="min-w-0 flex-1 truncate font-mono text-[13px]">{c.name}</span>
                          <ChangeBadge change={c.change} />
                        </li>
                      ))}
                    </ul>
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

const rollbackSchema = z.object({ message: z.string().trim(), force: z.boolean() });

function RollbackDialog({ number }: { number: number }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [dirty, setDirty] = useState(false);
  const draft = useQuery({ ...draftQuery, enabled: open });
  const form = useForm({ resolver: zodResolver(rollbackSchema), defaultValues: { message: "", force: false } });
  const force = useWatch({ control: form.control, name: "force" });
  const unpublished = dirty || (draft.data?.changes.length ?? 0) > 0;
  return (
    <FormDialog
      form={form}
      open={open}
      onOpenChange={(next) => {
        if (next) {
          form.reset({ message: "", force: false });
          setDirty(false);
        }
        setOpen(next);
      }}
      trigger={
        <Button variant="outline">
          <History data-icon="inline-start" />
          {t("revisions.rollback")}
        </Button>
      }
      title={t("revisions.rollbackTitle", { number })}
      description={t("revisions.rollbackNote", { number })}
      submitLabel={t("revisions.rollback")}
      destructive={unpublished && force}
      done={null}
      onSubmit={async ({ message, force }) => {
        try {
          const rev = await api.post<Revision>(`/v1/revisions/${number}/rollback`, { message, force });
          toast.success(t("revisions.rolledBack", { number: rev.number }));
          void navigate({ to: "/revisions/$number", params: { number: String(rev.number) } });
        } catch (e) {
          if (e instanceof ApiError && e.code === "dirty") {
            setDirty(true);
            throw new Error(t("revisions.dirty"));
          }
          throw e;
        }
      }}
    >
      <FormField control={form.control} name="message" label={t("revisions.message")} description={t("revisions.rollbackMessageNote", { number })}>
        {(field) => <Input {...field} placeholder={t("revisions.rollbackPlaceholder", { number })} />}
      </FormField>
      {unpublished && (
        <Alert className="border-warning/40 bg-waiting-wash">
          <AlertDescription className="flex flex-col gap-3">
            <span className="text-foreground">{t("revisions.dirtyNote", { count: draft.data?.changes.length ?? 0 })}</span>
            <FormField control={form.control} name="force">
              {({ value, onChange, id }) => (
                <Field orientation="horizontal">
                  <Checkbox id={id} checked={value} onCheckedChange={onChange} />
                  <FieldLabel htmlFor={id}>{t("revisions.force")}</FieldLabel>
                </Field>
              )}
            </FormField>
          </AlertDescription>
        </Alert>
      )}
    </FormDialog>
  );
}
