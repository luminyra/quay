import { zodResolver } from "@hookform/resolvers/zod";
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
import { ErrorAlert } from "@/components/error-alert";
import { FormDialog } from "@/components/form-dialog";
import { FormField } from "@/components/form-field";
import { PageHeader } from "@/components/page-header";
import { Section } from "@/components/section";
import { When } from "@/components/when";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Field, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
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
      <PageHeader
        title={t("revisions.title", { number: n })}
        description={
          r && (
            <span className="flex flex-col gap-1">
              <span className="text-foreground">{r.message}</span>
              <span className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
                {isActive && <Badge variant="success">{t("revisions.active")}</Badge>}
                <span>{t("overview.by", { author: r.author })}</span>
                <When value={r.created_at} />
                <code className="font-mono">{shortSHA(r.sha256)}</code>
                {r.restored_from ? (
                  <Link to="/revisions/$number" params={{ number: String(r.restored_from) }} className="text-link hover:underline">
                    {t("revisions.restoredFrom", { number: r.restored_from })}
                  </Link>
                ) : null}
              </span>
            </span>
          )
        }
        actions={
          r && (
            <>
              <Button variant="outline" onClick={() => download(r.document ?? "", `quay-revision-${n}.toml`)}>
                <Download data-icon="inline-start" />
                {t("revisions.download")}
              </Button>
              {can("publisher") && !isActive && overview.data && <RollbackDialog number={n} />}
            </>
          )
        }
      />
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
            <div className="flex flex-col gap-10">
              <Section title={diff.data.against ? t("revisions.against", { number: diff.data.against }) : t("revisions.first")}>
                {diff.data.changes.length === 0 ? (
                  <p className="text-sm text-muted-foreground">{t("revisions.noChanges")}</p>
                ) : (
                  <Card className="py-0">
                    <ul className="divide-y">
                      {diff.data.changes.map((c) => (
                        <li key={`${c.kind}/${c.name}`} className="flex items-center gap-3 px-4 py-2.5">
                          <Badge variant="outline" className="w-20 justify-start">
                            {t(`kinds.${c.kind}`)}
                          </Badge>
                          <span className="min-w-0 flex-1 truncate font-mono text-[13px]">{c.name}</span>
                          <ChangeBadge change={c.change} />
                        </li>
                      ))}
                    </ul>
                  </Card>
                )}
              </Section>
              {diff.data.diff && (
                <Card className="overflow-hidden py-0">
                  <DiffView diff={diff.data.diff} />
                </Card>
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
        <Alert className="border-warning/40 bg-lamp-wash">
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
