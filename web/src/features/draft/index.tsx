import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { Download, FileUp, Rocket, Undo2, Upload } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";

import { ChangeBadge } from "@/components/badges";
import { ConfirmDialog } from "@/components/confirm-dialog";
import { DiffView } from "@/components/diff-view";
import { ErrorAlert } from "@/components/error-alert";
import { FormDialog } from "@/components/form-dialog";
import { FormField } from "@/components/form-field";
import { PageHeader } from "@/components/page-header";
import { Problems } from "@/components/problems";
import { Section } from "@/components/section";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { Textarea } from "@/components/ui/textarea";
import { useSession } from "@/context/session";
import { api, ApiError, type Draft, type Revision } from "@/lib/api";
import { download } from "@/lib/download";
import { shortSHA } from "@/lib/format";
import { kindPath } from "@/lib/kinds";
import { draftQuery } from "@/lib/queries";

// DraftPage is the review before publishing: what the draft changes
// against the active revision, the TOML diff gateways would see, and what
// is wrong with it. Publishing sends the digest of the draft reviewed
// here, so a change made meanwhile is not published unseen.
export function DraftPage() {
  const { t } = useTranslation();
  const { can } = useSession();
  const draft = useQuery(draftQuery);
  const d = draft.data;
  const changes = d?.changes.length ?? 0;
  const problems = d?.problems.length ?? 0;
  const exportDraft = useMutation({ mutationFn: () => api.text("/v1/export"), onSuccess: (text) => download(text, "quay-draft.toml") });
  return (
    <>
      <PageHeader
        title={t("nav.pages.draft")}
        description={d ? (d.base ? t("draft.against", { number: d.base }) : t("draft.againstNone")) : t("draft.description")}
        actions={
          <>
            <Button variant="outline" disabled={exportDraft.isPending} onClick={() => exportDraft.mutate()}>
              {exportDraft.isPending ? <Spinner data-icon="inline-start" /> : <Download data-icon="inline-start" />}
              {t("draft.export")}
            </Button>
            {can("editor") && <ImportDialog />}
            {can("editor") && (
              <ConfirmDialog
                trigger={
                  <Button variant="outline" disabled={changes === 0}>
                    <Undo2 data-icon="inline-start" />
                    {t("draft.discard")}
                  </Button>
                }
                description={t("draft.discardConfirm", { count: changes })}
                confirmLabel={t("draft.discard")}
                onConfirm={() => api.post("/v1/draft/discard")}
              />
            )}
            {can("publisher") && d && <PublishDialog draft={d} onStale={() => void draft.refetch()} />}
          </>
        }
      />
      <ErrorAlert error={draft.error} className="mb-4" />
      {draft.isPending ? (
        <Skeleton className="h-80 w-full" />
      ) : (
        d && (
          <div className="flex flex-col gap-10">
            {problems > 0 && <Problems problems={d.problems} title={t("draft.problems", { count: problems })} />}
            <Section title={t("draft.changes")} description={changes === 0 ? t("draft.clean") : t("draft.changesNote", { count: changes })}>
              {changes > 0 && (
                <Card className="py-0">
                  <ul className="divide-y">
                    {d.changes.map((c) => (
                      <li key={`${c.kind}/${c.name}`} className="flex items-center gap-3 px-4 py-2.5">
                        <Badge variant="outline" className="w-20 justify-start">
                          {t(`kinds.${c.kind}`)}
                        </Badge>
                        {c.change === "removed" ? (
                          <span className="min-w-0 flex-1 truncate font-mono text-[13px] text-muted-foreground line-through">{c.name}</span>
                        ) : (
                          <Link to={`${kindPath[c.kind]}/$name`} params={{ name: c.name }} className="min-w-0 flex-1 truncate font-mono text-[13px] font-medium text-link hover:underline">
                            {c.name}
                          </Link>
                        )}
                        <ChangeBadge change={c.change} />
                      </li>
                    ))}
                  </ul>
                </Card>
              )}
            </Section>
            {changes > 0 && (
              <Section title={t("draft.diff")} description={t("draft.digest", { sha: shortSHA(d.sha256) })}>
                <Card className="overflow-hidden py-0">
                  <DiffView diff={d.diff} />
                </Card>
              </Section>
            )}
          </div>
        )
      )}
    </>
  );
}

const publishSchema = z.object({ message: z.string().trim().min(1) });

function PublishDialog({ draft, onStale }: { draft: Draft; onStale: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(publishSchema), defaultValues: { message: "" } });
  const blocked = draft.changes.length === 0 || draft.problems.length > 0;
  return (
    <FormDialog
      form={form}
      open={open}
      onOpenChange={(next) => {
        if (next) form.reset({ message: "" });
        setOpen(next);
      }}
      trigger={
        <Button disabled={blocked} title={draft.problems.length > 0 ? t("draft.blocked") : undefined}>
          <Rocket data-icon="inline-start" />
          {t("draft.publish")}
        </Button>
      }
      title={t("draft.publishTitle")}
      description={t("draft.publishNote", { count: draft.changes.length, sha: shortSHA(draft.sha256) })}
      submitLabel={t("draft.publish")}
      done={null}
      onSubmit={async ({ message }) => {
        try {
          const rev = await api.post<Revision>("/v1/revisions", { message, draft_sha256: draft.sha256 });
          toast.success(t("draft.published", { number: rev.number }));
          void navigate({ to: "/revisions/$number", params: { number: String(rev.number) } });
        } catch (e) {
          if (e instanceof ApiError && e.status === 409) onStale();
          throw e;
        }
      }}
    >
      <FormField control={form.control} name="message" label={t("draft.message")} description={t("draft.messageNote")}>
        {(field) => <Textarea {...field} autoFocus rows={3} placeholder={t("draft.messagePlaceholder")} />}
      </FormField>
    </FormDialog>
  );
}

// ImportDialog replaces the whole draft with a TOML document, pasted or
// read from a file: auth.providers, clusters and routes, as quay's own
// configuration has them.
function ImportDialog() {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const run = useMutation({
    meta: { inline: true },
    mutationFn: () => api.postText<Draft>("/v1/draft/import", text, "application/toml"),
    onSuccess: (d) => {
      setOpen(false);
      toast.success(t("draft.imported", { count: d.changes.length }));
    },
  });
  const problems = run.error instanceof ApiError ? run.error.problems : [];
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (next) {
          run.reset();
          setText("");
        }
        setOpen(next);
      }}
    >
      <DialogTrigger
        render={
          <Button variant="outline">
            <Upload data-icon="inline-start" />
            {t("draft.import")}
          </Button>
        }
      />
      <DialogContent className="max-h-[90svh] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{t("draft.importTitle")}</DialogTitle>
          <DialogDescription>{t("draft.importNote")}</DialogDescription>
        </DialogHeader>
        <div className="-mx-6 flex flex-col gap-3 overflow-y-auto px-6 py-1">
          <Button variant="outline" size="sm" className="w-fit" nativeButton={false} render={<label />}>
            <FileUp data-icon="inline-start" />
            {t("draft.chooseFile")}
            <input
              type="file"
              accept=".toml,application/toml,text/plain"
              className="sr-only"
              onChange={async (e) => {
                const f = e.target.files?.[0];
                if (f) setText(await f.text());
                e.target.value = "";
              }}
            />
          </Button>
          <Textarea aria-label={t("draft.importTitle")} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} placeholder={'[[clusters]]\nname = "orders"\n…'} className="min-h-72 font-mono text-[13px] leading-5" />
          {problems.length > 0 ? <Problems problems={problems} /> : <ErrorAlert error={run.error} />}
        </div>
        <DialogFooter>
          <DialogClose render={<Button variant="ghost" />}>{t("common.cancel")}</DialogClose>
          <Button variant="destructive" disabled={!text.trim() || run.isPending} onClick={() => run.mutate()}>
            {run.isPending && <Spinner />}
            {t("draft.replace")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
