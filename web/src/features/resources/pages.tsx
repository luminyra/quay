import { zodResolver } from "@hookform/resolvers/zod";
import { ConfirmDialog } from "@luminyra/console/confirm-dialog";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { DetailError, DetailHeader, DetailHeaderSkeleton } from "@luminyra/console/detail-header";
import { PageHeader } from "@luminyra/console/page-header";
import { Alert, AlertAction, AlertDescription, AlertTitle } from "@luminyra/console/ui/alert";
import { Button } from "@luminyra/console/ui/button";
import { Card } from "@luminyra/console/ui/card";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { Spinner } from "@luminyra/console/ui/spinner";
import { Tabs, TabsList, TabsTrigger } from "@luminyra/console/ui/tabs";
import { Textarea } from "@luminyra/console/ui/textarea";
import { Unsaved } from "@luminyra/console/unsaved";
import { When } from "@luminyra/console/when";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { Braces, FileDiff, ListChecks, RefreshCw, Save, Trash2 } from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { type DeepPartial, type FieldValues, type Path, useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";

import { ChangeBadge } from "@/components/badges";
import { Problems } from "@/components/problems";
import { useSession } from "@/context/session";
import { api, ApiError, enc, type Item, type Kind, type Problem } from "@/lib/api";
import { kindIcon, kindKey, kindPath, newName } from "@/lib/kinds";
import { draftQuery, resourcesQuery } from "@/lib/queries";
import { applyPatch, type Obj } from "@/lib/spec";
import { specToTOML, tomlToSpec } from "@/lib/toml";

import { clusterForm } from "./cluster-form";
import { type Asking, fieldOf, type FormDef } from "./form-def";
import { providerForm } from "./provider-form";
import { routeForm } from "./route-form";
import { summary } from "./summary";

type Tab = "form" | "toml";

// ResourceEditor is a resource's page: a form for its common settings and
// the whole resource as TOML, which the form leaves alone where it has no
// field. Saving puts the resource in the draft, with the version it was
// read at, so that a change made meanwhile is not overwritten; nothing
// reaches a gateway until the draft is published.
function ResourceEditor<V extends FieldValues>({ kind, def }: { kind: Kind; def: FormDef<V> }) {
  const { t } = useTranslation();
  const { can } = useSession();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { name } = useParams({ strict: false }) as { name: string };
  const asked = useSearch({ strict: false }) as Asking;
  const creating = name === newName;
  const editable = can("editor");
  const path = `/v1/resources/${kind}/${enc(name)}`;
  const item = useQuery({ queryKey: ["resource", kind, name], queryFn: () => api.get<Item>(path), enabled: !creating, staleTime: Infinity, refetchOnWindowFocus: false, retry: (n, e) => !(e instanceof ApiError && e.status === 404) && n < 1 });
  const others = useQuery(resourcesQuery());
  const draft = useQuery(draftQuery);
  const listed = others.data?.find((r) => r.kind === kind && r.name === name);
  const schema = useMemo(() => def.schema(t), [def, t]);
  const form = useForm<V>({ resolver: zodResolver(schema as never) as never, disabled: !editable });
  const [tab, setTab] = useState<Tab>("form");
  const [toml, setTOML] = useState("");
  const [tomlError, setTOMLError] = useState("");
  // base is the spec the form patches: as read, or as last typed as TOML.
  const [base, setBase] = useState<Obj>({});
  const loaded = useRef<number | null>(null);
  // edited says that something was typed before the open tab was, or as TOML;
  // saved, that the page goes on by itself.
  const [edited, setEdited] = useState(false);
  const { isDirty } = form.formState;
  const saved = useRef(false);

  const load = (spec: Obj) => {
    setBase(spec);
    setEdited(false);
    form.reset(def.values(spec));
    setTOML(specToTOML(spec));
    setTOMLError("");
  };
  useEffect(() => {
    if (creating) {
      if (loaded.current !== 0) {
        loaded.current = 0;
        load(def.start?.(asked) ?? { name: "" });
      }
    } else if (item.data && loaded.current !== item.data.version) {
      loaded.current = item.data.version;
      load(item.data.spec);
    }
    // load is the same function every render; only a new version reloads.
  }, [creating, item.data]);

  // current is the spec as the open tab has it, or why it cannot be read.
  const fromForm = (v: V): Obj => applyPatch(base, def.patch(v, base));
  const typed = useWatch({ control: form.control }) as DeepPartial<V>;
  // shown is the same for the preview: of a TOML that cannot be read, what was
  // last read.
  const last = useRef<Obj>({});
  const shown = useMemo(() => {
    try {
      last.current = tab === "toml" ? tomlToSpec(toml) : Object.keys(typed).length ? fromForm(form.getValues()) : base;
    } catch {
      // Half a line of TOML is on its way to a whole one.
    }
    return last.current;
    // fromForm reads base, and the form holds what typed says.
  }, [tab, toml, typed, base]);
  const page = useRef<HTMLDivElement>(null);
  const goTo = (section: string) => {
    if (tab === "toml") {
      switchTab("form");
    }
    // The popover that asked gives the focus back first, as it goes away, which
    // takes as long as its motion.
    const until = performance.now() + 1000;
    const wait = () => {
      if (document.querySelector("[data-slot=popover-content]") && performance.now() < until) requestAnimationFrame(wait);
      else setTimeout(() => focus(section));
    };
    requestAnimationFrame(wait);
  };
  const focus = (section: string) => {
    const at = [...(page.current?.querySelectorAll("section") ?? [])].find((s) => s.getAttribute("aria-label") === section);
    at?.scrollIntoView({ block: "center" });
    at?.querySelector<HTMLElement>("input, button")?.focus({ preventScroll: true });
  };
  const switchTab = (next: Tab) => {
    if (next === tab) return;
    if (isDirty) setEdited(true);
    if (next === "toml") {
      setTOML(specToTOML(fromForm(form.getValues())));
      setTOMLError("");
    } else {
      try {
        const spec = tomlToSpec(toml);
        setBase(spec);
        form.reset(def.values(spec));
      } catch (e) {
        setTOMLError((e as Error).message);
        return;
      }
    }
    setTab(next);
  };

  const save = useMutation({
    meta: { inline: true },
    mutationFn: async (spec: Obj) => {
      const target = creating ? String(spec.name ?? "") : name;
      if (!creating) spec = { ...spec, name };
      return { target, saved: await api.put<Item>(`/v1/resources/${kind}/${enc(target)}`, { spec, version: creating ? 0 : (item.data?.version ?? 0) }) };
    },
    onSuccess: ({ target, saved: item }) => {
      toast.success(t("resources.saved", { name: target }));
      queryClient.setQueryData(["resource", kind, target], item);
      saved.current = creating;
      if (creating) void navigate({ to: `${kindPath[kind]}/$name`, params: { name: target }, replace: true });
    },
    onError: (e) => {
      if (!(e instanceof ApiError)) return;
      for (const p of e.problems) {
        const field = fieldOf(def.fields, p.field);
        if (field && tab === "form") form.setError(field as Path<V>, { type: "server", message: p.message });
      }
    },
  });
  const submit = () => {
    save.reset();
    if (tab === "form") {
      void form.handleSubmit((v) => save.mutate(fromForm(v)))();
      return;
    }
    try {
      save.mutate(tomlToSpec(toml));
    } catch (e) {
      setTOMLError((e as Error).message);
    }
  };
  const reload = async () => {
    save.reset();
    loaded.current = null;
    await item.refetch();
  };

  const conflict = save.error instanceof ApiError && (save.error.reason === "RESOURCE_EXISTS" || save.error.reason === "RESOURCE_STALE");
  const serverProblems: Problem[] = save.error instanceof ApiError ? save.error.problems : [];
  const draftProblems = (draft.data?.problems ?? []).filter((p) => p.kind === kind && p.name === name);
  const key = kindKey[kind];
  const notFound = item.error instanceof ApiError && item.error.status === 404;

  const actions = editable && !notFound && !creating && item.data && (
    <ConfirmDialog
      trigger={
        <Button variant="outline" className="text-destructive">
          <Trash2 data-icon="inline-start" />
          {t("common.delete")}
        </Button>
      }
      description={t("resources.deleteConfirm", { name })}
      onConfirm={() => api.del(path, { version: item.data!.version })}
      onDone={() => {
        saved.current = true;
        void navigate({ to: kindPath[kind] });
      }}
    />
  );

  if (item.error && !item.data && !notFound) return <DetailError name={name} error={item.error} />;
  return (
    <>
      <Unsaved dirty={editable && (isDirty || edited)} saved={saved} />
      {creating || notFound ? (
        <PageHeader title={creating ? t(`${key}.new`) : name} description={creating ? t(`${key}.newNote`) : undefined} actions={notFound ? undefined : actions} />
      ) : item.isPending ? (
        <DetailHeaderSkeleton name={name} />
      ) : (
        <DetailHeader
          name={name}
          icon={kindIcon[kind]}
          label={t(`kinds.${kind}`)}
          status={listed?.change && <ChangeBadge change={listed.change} />}
          description={
            item.data && (
              <>
                <span>{t(`kinds.${kind}`)}</span>
                <span>{t("resources.version", { version: item.data.version })}</span>
              </>
            )
          }
          actions={actions}
          facts={
            item.data
              ? [
                  // The preview says it better.
                  ...(def.Preview ? [] : [[t(`${key}.summary`), <span key="summary" className="font-mono text-[13px] [overflow-wrap:anywhere]">{summary(item.data)}</span>] satisfies [string, ReactNode]]),
                  [
                    t("resources.updated"),
                    <span key="updated" className="flex flex-col">
                      <When value={item.data.updated_at} ago />
                      <span className="text-xs font-normal text-muted-foreground">{t("resources.updatedBy", { who: item.data.updated_by })}</span>
                    </span>,
                  ],
                ]
              : []
          }
        />
      )}
      {notFound ? (
        <Alert className="max-w-2xl">
          <AlertTitle>{t("resources.notFound")}</AlertTitle>
          <AlertDescription>{listed?.change === "removed" ? t("resources.removedNote") : t("resources.notFoundNote")}</AlertDescription>
          <AlertAction>
            <Button size="sm" variant="outline" nativeButton={false} render={<Link to={kindPath[kind]} />}>
              {t(`nav.pages.${key}`)}
            </Button>
          </AlertAction>
        </Alert>
      ) : (
        <div ref={page} className="flex flex-col gap-5">
          <ErrorAlert error={item.error} />
          {conflict && (
            <Alert variant="destructive">
              <AlertTitle>{creating ? t("resources.exists") : t("resources.stale")}</AlertTitle>
              <AlertDescription>{creating ? save.error?.message : t("resources.staleNote")}</AlertDescription>
              {!creating && (
                <AlertAction>
                  <Button size="sm" variant="outline" onClick={() => void reload()}>
                    <RefreshCw data-icon="inline-start" />
                    {t("resources.reload")}
                  </Button>
                </AlertAction>
              )}
            </Alert>
          )}
          {save.error && !conflict && serverProblems.length === 0 && <ErrorAlert error={save.error} />}
          <Problems problems={serverProblems} title={t("resources.rejected")} own />
          {draftProblems.length > 0 && serverProblems.length === 0 && <Problems problems={draftProblems} title={t("resources.draftProblems")} own />}
          {!editable && <p className="text-sm text-muted-foreground">{t("resources.readOnly")}</p>}

          {def.Preview && (creating || item.data) && <def.Preview spec={shown} others={others.data ?? []} edit={editable ? goTo : undefined} />}

          <Tabs value={tab} onValueChange={(v) => switchTab(v as Tab)}>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <TabsList>
                <TabsTrigger value="form">
                  <ListChecks />
                  {t("resources.form")}
                </TabsTrigger>
                <TabsTrigger value="toml">
                  <Braces />
                  {t("resources.advanced")}
                </TabsTrigger>
              </TabsList>
              {listed?.change && (
                <Button size="sm" variant="ghost" nativeButton={false} render={<Link to="/draft" />}>
                  <FileDiff data-icon="inline-start" />
                  {t("resources.inDraft")}
                </Button>
              )}
            </div>
          </Tabs>
          {tomlError && <ErrorAlert error={t("resources.tomlError", { reason: tomlError })} />}

          {!creating && item.isPending ? (
            <Skeleton className="h-96 w-full" />
          ) : tab === "form" ? (
            <form
              noValidate
              onSubmit={(e) => {
                e.preventDefault();
                submit();
              }}
            >
              <def.Fields form={form} control={form.control} others={others.data ?? []} creating={creating} spec={base} />
            </form>
          ) : (
            <Card className="gap-3 px-4 py-4">
              <p className="text-xs text-muted-foreground">{t(`${key}.tomlNote`)}</p>
              <Textarea
                aria-label={t("resources.advanced")}
                value={toml}
                readOnly={!editable}
                onChange={(e) => {
                  setTOML(e.target.value);
                  setEdited(true);
                  setTOMLError("");
                }}
                spellCheck={false}
                className="min-h-[28rem] font-mono text-[13px] leading-5"
              />
            </Card>
          )}
          {editable && (creating || item.data) && (
            // In sight however far the form is scrolled.
            <div className="sticky bottom-0 z-10 flex justify-end rounded-xl border bg-popover p-3 shadow-lg">
              <Button onClick={submit} disabled={save.isPending}>
                {save.isPending ? <Spinner data-icon="inline-start" /> : <Save data-icon="inline-start" />}
                {t("resources.saveDraft")}
              </Button>
            </div>
          )}
        </div>
      )}
    </>
  );
}

// Each resource's page is its own editor, started afresh for another.
function Page<V extends FieldValues>({ kind, def }: { kind: Kind; def: FormDef<V> }) {
  const { name } = useParams({ strict: false }) as { name: string };
  return <ResourceEditor key={name} kind={kind} def={def} />;
}

export function RoutePage() {
  return <Page kind="route" def={routeForm} />;
}

export function ClusterPage() {
  return <Page kind="cluster" def={clusterForm} />;
}

export function ProviderPage() {
  return <Page kind="provider" def={providerForm} />;
}
