import { Row, Settings } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { FieldGroup } from "@luminyra/console/ui/field";
import type { TFunction } from "i18next";
import { Plus, X } from "lucide-react";
import { useFieldArray, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { ChoiceField, PickField, SelectField, SwitchField, TextField } from "@/components/fields";
import type { Item } from "@/lib/api";
import { applyPatch, compact, get, mergeRows, num, objs, type Obj, splitList, str, strs } from "@/lib/spec";

import { type FormDef, type FormProps } from "./form-def";
import { RouteWay, type Step } from "./route-way";
import { duration, listText, nameField, number } from "./validators";

const schema = (t: TFunction) =>
  z.object({
    name: nameField(t),
    matchMode: z.enum(["prefix", "path"]),
    matchValue: z.string().trim().refine((v) => v === "" || v.startsWith("/"), t("form.slash")),
    hosts: listText,
    methods: listText,
    targetMode: z.enum(["cluster", "split"]),
    cluster: z.string(),
    split: z.array(z.object({ cluster: z.string(), weight: number(t) })),
    authMode: z.enum(["providers", "public"]),
    providers: z.array(z.string()),
    scopes: listText,
    timeout: duration(t),
    streamTimeout: duration(t),
    globalRate: number(t),
    globalBurst: number(t),
    ipRate: number(t),
    ipBurst: number(t),
    subjectRate: number(t),
    subjectPer: duration(t),
    subjectBurst: number(t),
    cors: z.boolean(),
    corsOrigins: listText,
    corsMethods: listText,
    corsHeaders: listText,
    corsCredentials: z.boolean(),
    corsMaxAge: duration(t),
  });

export type RouteValues = z.output<ReturnType<typeof schema>>;

function values(s: Obj): RouteValues {
  return {
    name: str(s, "name"),
    matchMode: str(s, "match.path") ? "path" : "prefix",
    matchValue: str(s, "match.path") || str(s, "match.prefix"),
    hosts: strs(s, "match.hosts").join(", "),
    methods: strs(s, "match.methods").join(", "),
    targetMode: objs(s, "split").length > 0 ? "split" : "cluster",
    cluster: str(s, "cluster"),
    split: objs(s, "split").map((x) => ({ cluster: String(x.cluster ?? ""), weight: x.weight === undefined ? "" : String(x.weight) })),
    authMode: get(s, "plugins.auth.public") === true ? "public" : "providers",
    providers: strs(s, "plugins.auth.providers"),
    scopes: strs(s, "plugins.auth.scopes").join(", "),
    timeout: str(s, "timeout"),
    streamTimeout: str(s, "stream_timeout"),
    globalRate: str(s, "plugins.rate_limit.global.rate"),
    globalBurst: str(s, "plugins.rate_limit.global.burst"),
    ipRate: str(s, "plugins.rate_limit.per_ip.rate"),
    ipBurst: str(s, "plugins.rate_limit.per_ip.burst"),
    subjectRate: str(s, "plugins.rate_limit.per_subject.rate"),
    subjectPer: str(s, "plugins.rate_limit.per_subject.per"),
    subjectBurst: str(s, "plugins.rate_limit.per_subject.burst"),
    cors: get(s, "plugins.cors") !== undefined,
    corsOrigins: strs(s, "plugins.cors.allowed_origins").join(", "),
    corsMethods: strs(s, "plugins.cors.allowed_methods").join(", "),
    corsHeaders: strs(s, "plugins.cors.allowed_headers").join(", "),
    corsCredentials: get(s, "plugins.cors.allow_credentials") === true,
    corsMaxAge: str(s, "plugins.cors.max_age"),
  };
}

function patch(v: RouteValues, s: Obj): Record<string, unknown> {
  const out: Record<string, unknown> = {
    name: v.name,
    "match.prefix": v.matchMode === "prefix" ? v.matchValue : undefined,
    "match.path": v.matchMode === "path" ? v.matchValue : undefined,
    "match.hosts": splitList(v.hosts),
    "match.methods": splitList(v.methods).map((m) => m.toUpperCase()),
    cluster: v.targetMode === "cluster" ? v.cluster : undefined,
    split: v.targetMode === "split" ? mergeRows(objs(s, "split"), v.split.filter((x) => x.cluster).map((x) => compact({ cluster: x.cluster, weight: num(x.weight) })), "cluster") : undefined,
    "plugins.auth.public": v.authMode === "public" ? true : undefined,
    "plugins.auth.providers": v.authMode === "providers" ? v.providers : undefined,
    "plugins.auth.scopes": v.authMode === "providers" ? splitList(v.scopes) : undefined,
    timeout: v.timeout,
    stream_timeout: v.streamTimeout,
    "plugins.rate_limit.global.rate": num(v.globalRate),
    "plugins.rate_limit.global.burst": num(v.globalBurst),
    "plugins.rate_limit.per_ip.rate": num(v.ipRate),
    "plugins.rate_limit.per_ip.burst": num(v.ipBurst),
    "plugins.rate_limit.per_subject.rate": num(v.subjectRate),
    "plugins.rate_limit.per_subject.per": v.subjectPer,
    "plugins.rate_limit.per_subject.burst": num(v.subjectBurst),
  };
  if (!v.cors) {
    out["plugins.cors"] = undefined;
  } else {
    out["plugins.cors.allowed_origins"] = splitList(v.corsOrigins);
    out["plugins.cors.allowed_methods"] = splitList(v.corsMethods).map((m) => m.toUpperCase());
    out["plugins.cors.allowed_headers"] = splitList(v.corsHeaders);
    out["plugins.cors.allow_credentials"] = v.corsCredentials || undefined;
    out["plugins.cors.max_age"] = v.corsMaxAge;
  }
  return out;
}

function RouteFields({ control, others, creating }: FormProps<RouteValues>) {
  const { t } = useTranslation();
  const [targetMode, authMode, cors] = useWatch({ control, name: ["targetMode", "authMode", "cors"] });
  const split = useFieldArray({ control, name: "split" });
  const clusters = others.filter((r) => r.kind === "cluster" && r.change !== "removed").map((r) => r.name);
  const providers = others.filter((r) => r.kind === "provider" && r.change !== "removed").map((r) => r.name);
  const clusterItems = (current: string) => [...new Set([...clusters, ...(current ? [current] : [])])].map((n) => ({ value: n, label: n }));
  const cluster = useWatch({ control, name: "cluster" });
  return (
    <Settings>
      <Row title={t("routes.match")} description={t("routes.matchNote")}>
        <FieldGroup className="gap-5">
          {creating && <TextField control={control} name="name" label={t("common.name")} description={t("form.nameNote")} mono placeholder="orders" />}
          <div className="grid gap-5 sm:grid-cols-[auto_1fr] sm:items-start">
            <ChoiceField control={control} name="matchMode" label={t("routes.matchBy")} items={[{ value: "prefix", label: t("routes.prefix") }, { value: "path", label: t("routes.path") }]} />
            <TextField control={control} name="matchValue" label={t("routes.matchValue")} mono placeholder="/v1/orders" />
          </div>
          <div className="grid gap-5 sm:grid-cols-2">
            <TextField control={control} name="hosts" label={t("routes.hosts")} description={t("form.listNote")} mono placeholder="api.example.com" />
            <TextField control={control} name="methods" label={t("routes.methods")} description={t("routes.methodsNote")} mono placeholder="GET, POST, OPTIONS" />
          </div>
        </FieldGroup>
      </Row>

      <Row title={t("routes.target")} description={t("routes.targetNote")}>
        <FieldGroup className="gap-5">
          <ChoiceField control={control} name="targetMode" label={t("routes.sendTo")} items={[{ value: "cluster", label: t("routes.oneCluster") }, { value: "split", label: t("routes.split") }]} />
          {targetMode === "cluster" ? (
            <SelectField control={control} name="cluster" label={t("routes.cluster")} items={clusterItems(cluster)} placeholder={t("routes.pickCluster")} className="sm:max-w-sm" />
          ) : (
            <div className="flex flex-col gap-3">
              {split.fields.map((f, i) => (
                <div key={f.id} className="grid grid-cols-[1fr_6rem_auto] items-start gap-2">
                  <SelectField control={control} name={`split.${i}.cluster`} label={i === 0 ? t("routes.cluster") : undefined} ariaLabel={i === 0 ? undefined : t("routes.cluster")} items={clusterItems("")} placeholder={t("routes.pickCluster")} />
                  <TextField control={control} name={`split.${i}.weight`} label={i === 0 ? t("routes.weight") : undefined} ariaLabel={i === 0 ? undefined : t("routes.weight")} mono placeholder="50" />
                  <Button type="button" variant="ghost" size="icon" className={i === 0 ? "mt-7" : ""} aria-label={t("common.remove")} onClick={() => split.remove(i)}>
                    <X />
                  </Button>
                </div>
              ))}
              <Button type="button" variant="outline" size="sm" className="w-fit" onClick={() => split.append({ cluster: "", weight: "" })}>
                <Plus data-icon="inline-start" />
                {t("routes.addShare")}
              </Button>
              <p className="text-xs text-muted-foreground">{t("routes.splitNote")}</p>
            </div>
          )}
        </FieldGroup>
      </Row>

      <Row title={t("routes.auth")} description={t("routes.authNote")}>
        <FieldGroup className="gap-5">
          <ChoiceField control={control} name="authMode" label={t("routes.callers")} items={[{ value: "providers", label: t("routes.authenticated") }, { value: "public", label: t("routes.public") }]} />
          {authMode === "providers" && (
            <>
              <PickField control={control} name="providers" label={t("routes.providers")} description={t("routes.providersNote")} items={providers} empty={t("routes.noProviders")} />
              <TextField control={control} name="scopes" label={t("routes.scopes")} description={t("routes.scopesNote")} mono placeholder="orders.read" />
            </>
          )}
        </FieldGroup>
      </Row>

      <Row title={t("routes.timeouts")} description={t("form.durationNote")}>
        <div className="grid gap-5 sm:grid-cols-2">
          <TextField control={control} name="timeout" label={t("routes.timeout")} description={t("routes.timeoutNote")} mono placeholder="30s" />
          <TextField control={control} name="streamTimeout" label={t("routes.streamTimeout")} description={t("routes.streamTimeoutNote")} mono placeholder="1h" />
        </div>
      </Row>

      <Row title={t("routes.rateLimits")} description={t("routes.rateLimitsNote")}>
        <div className="flex flex-col gap-5">
          <LimitRow label={t("routes.global")} control={control} rate="globalRate" burst="globalBurst" />
          <LimitRow label={t("routes.perIP")} control={control} rate="ipRate" burst="ipBurst" />
          <LimitRow label={t("routes.perSubject")} control={control} rate="subjectRate" burst="subjectBurst" per="subjectPer" />
        </div>
      </Row>

      <Row title="CORS" description={t("routes.corsNote")}>
        <FieldGroup className="gap-5">
          <SwitchField control={control} name="cors" label={t("routes.corsOn")} />
          {cors && (
            <>
              <TextField control={control} name="corsOrigins" label={t("routes.corsOrigins")} description={t("form.listNote")} mono placeholder="https://app.example.com" />
              <div className="grid gap-5 sm:grid-cols-2">
                <TextField control={control} name="corsMethods" label={t("routes.corsMethods")} mono placeholder="GET, POST" />
                <TextField control={control} name="corsHeaders" label={t("routes.corsHeaders")} mono placeholder="Authorization, Content-Type" />
              </div>
              <div className="grid gap-5 sm:grid-cols-2 sm:items-end">
                <TextField control={control} name="corsMaxAge" label={t("routes.corsMaxAge")} mono placeholder="10m" />
                <SwitchField control={control} name="corsCredentials" label={t("routes.corsCredentials")} />
              </div>
            </>
          )}
        </FieldGroup>
      </Row>
    </Settings>
  );
}

function LimitRow({ label, control, rate, burst, per }: { label: string; control: FormProps<RouteValues>["control"]; rate: keyof RouteValues; burst: keyof RouteValues; per?: keyof RouteValues }) {
  const { t } = useTranslation();
  return (
    <fieldset className="grid grid-cols-3 items-start gap-3 sm:grid-cols-[10rem_1fr_1fr_1fr]">
      <legend className="sr-only">{label}</legend>
      <span aria-hidden="true" className="col-span-3 text-sm font-medium sm:col-span-1 sm:pt-9">
        {label}
      </span>
      <TextField control={control} name={rate} label={t("routes.rate")} mono placeholder="—" />
      <TextField control={control} name={burst} label={t("routes.burst")} mono placeholder="—" />
      {per ? <TextField control={control} name={per} label={t("routes.per")} mono placeholder="1s" /> : <span />}
    </fieldset>
  );
}

const sections = { match: "routes.match", target: "routes.target", auth: "routes.auth", rateLimits: "routes.rateLimits" } as const satisfies Record<Step, string>;

function Preview({ spec, others, edit }: { spec: Obj; others: Item[]; edit?: (section: string) => void }) {
  const { t } = useTranslation();
  return <RouteWay spec={spec} others={others} edit={edit && ((step) => edit(t(sections[step])))} />;
}

export const routeForm: FormDef<RouteValues> = {
  Preview,
  start: ({ host, path, cluster }) => applyPatch({ name: "" }, { "match.hosts": host ? [host] : undefined, "match.prefix": path, cluster }),
  schema,
  values,
  patch,
  Fields: RouteFields,
  fields: {
    name: "name",
    match: "matchValue",
    "match.hosts": "hosts",
    "match.methods": "methods",
    cluster: "cluster",
    split: "targetMode",
    "plugins.auth": "providers",
    "plugins.auth.scopes": "scopes",
    timeout: "timeout",
    stream_timeout: "streamTimeout",
    "plugins.rate_limit.global": "globalRate",
    "plugins.rate_limit.per_ip": "ipRate",
    "plugins.rate_limit.per_subject": "subjectRate",
    "plugins.cors": "corsOrigins",
  },
};
