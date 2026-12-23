import { Row, Settings } from "@luminyra/console/section";
import { Alert, AlertDescription, AlertTitle } from "@luminyra/console/ui/alert";
import { Button } from "@luminyra/console/ui/button";
import { FieldGroup } from "@luminyra/console/ui/field";
import type { TFunction } from "i18next";
import { KeySquare, Plus, X } from "lucide-react";
import { useFieldArray, useWatch } from "react-hook-form";
import { Trans, useTranslation } from "react-i18next";
import { z } from "zod";

import { ChoiceField, SwitchField, TextField } from "@/components/fields";
import { compact, get, mergeRows, objs, type Obj, splitList, str, strs } from "@/lib/spec";

import type { FormDef, FormProps } from "./form-def";
import { duration, nameField, reference } from "./validators";

export const providerKinds = ["jwt", "ward", "api_key", "hmac", "mtls"] as const;
export type ProviderKind = (typeof providerKinds)[number];

// providerKind is which of the five a provider is: the one key it has.
export function providerKind(spec: Obj): ProviderKind | undefined {
  return providerKinds.find((k) => spec[k] !== undefined);
}

const schema = (t: TFunction) =>
  z.object({
    name: nameField(t),
    kind: z.enum(providerKinds),
    issuer: z.string().trim(),
    audience: z.string(),
    jwksSource: z.enum(["jwks_url", "oidc"]),
    jwksURL: z.string().trim(),
    apps: z.string(),
    prefix: z.string().trim(),
    header: z.string().trim(),
    bearer: z.boolean(),
    storeURL: z.string().trim(),
    storeToken: reference(t),
    cacheTTL: duration(t),
    hmacKeys: z.array(z.object({ id: z.string().trim(), secret: reference(t), subject: z.string().trim() })),
    allow: z.string(),
  });

export type ProviderValues = z.output<ReturnType<typeof schema>>;

function values(s: Obj): ProviderValues {
  const kind = providerKind(s) ?? "jwt";
  return {
    name: str(s, "name"),
    kind,
    issuer: str(s, `${kind}.issuer`),
    audience: strs(s, "jwt.audience").join(", "),
    jwksSource: get(s, "jwt.oidc") === true ? "oidc" : "jwks_url",
    jwksURL: str(s, `${kind}.jwks_url`),
    apps: strs(s, "ward.apps").join(", "),
    prefix: str(s, "api_key.prefix"),
    header: str(s, "api_key.header"),
    bearer: get(s, "api_key.bearer") === true,
    storeURL: str(s, "api_key.store.url"),
    storeToken: str(s, "api_key.store.token"),
    cacheTTL: str(s, "api_key.cache_ttl"),
    hmacKeys: objs(s, "hmac.keys").map((k) => ({ id: String(k.id ?? ""), secret: String(k.secret ?? ""), subject: String(k.subject ?? "") })),
    allow: strs(s, "mtls.allow").join(", "),
  };
}

function patch(v: ProviderValues, s: Obj): Record<string, unknown> {
  // Changing the kind takes the other kinds' tables away.
  const out: Record<string, unknown> = Object.fromEntries(providerKinds.filter((k) => k !== v.kind).map((k) => [k, undefined]));
  out.name = v.name;
  switch (v.kind) {
    case "jwt":
      Object.assign(out, {
        "jwt.issuer": v.issuer,
        "jwt.audience": splitList(v.audience),
        "jwt.oidc": v.jwksSource === "oidc" ? true : undefined,
        "jwt.jwks_url": v.jwksSource === "jwks_url" ? v.jwksURL : undefined,
      });
      break;
    case "ward":
      Object.assign(out, { "ward.issuer": v.issuer, "ward.apps": splitList(v.apps), "ward.jwks_url": v.jwksURL });
      break;
    case "api_key":
      Object.assign(out, {
        "api_key.prefix": v.prefix,
        "api_key.header": v.header,
        "api_key.bearer": v.bearer || undefined,
        "api_key.store.url": v.storeURL,
        "api_key.store.token": v.storeURL ? v.storeToken : undefined,
        "api_key.cache_ttl": v.cacheTTL,
      });
      break;
    case "hmac":
      out["hmac.keys"] = mergeRows(objs(s, "hmac.keys"), v.hmacKeys.filter((k) => k.id).map((k) => compact({ id: k.id, secret: k.secret, subject: k.subject })), "id");
      // A key without the reference in the form keeps its secret_file.
      break;
    case "mtls":
      out["mtls.allow"] = splitList(v.allow);
      break;
  }
  return out;
}

function ProviderFields({ control, creating, spec }: FormProps<ProviderValues>) {
  const { t } = useTranslation();
  const kind = useWatch({ control, name: "kind" });
  const jwksSource = useWatch({ control, name: "jwksSource" });
  const storeURL = useWatch({ control, name: "storeURL" });
  const hmacKeys = useFieldArray({ control, name: "hmacKeys" });
  const listedKeys = objs(spec, "api_key.keys").length;
  return (
    <Settings>
      <Row title={t("providers.kind")} description={t("providers.kindNote")}>
        <FieldGroup className="gap-5">
          {creating && <TextField control={control} name="name" label={t("common.name")} description={t("form.nameNote")} mono placeholder="users" />}
          <ChoiceField control={control} name="kind" label={t("providers.kind")} description={t(`providers.kinds.${kind}`)} items={providerKinds.map((k) => ({ value: k, label: t(`providers.kindNames.${k}`) }))} />
        </FieldGroup>
      </Row>

      {(kind === "api_key" || kind === "hmac") && (
        <Alert className="rounded-none border-0 border-b sm:px-5">
          <KeySquare />
          <AlertTitle>{t("providers.secretsTitle")}</AlertTitle>
          <AlertDescription>
            <p>
              <Trans i18nKey="providers.secretsNote" components={{ code: <code className="rounded bg-muted px-1 font-mono text-[12px]" /> }} />
            </p>
          </AlertDescription>
        </Alert>
      )}

      <Row title={t("providers.settings")}>
        <FieldGroup className="gap-5">
          {kind === "jwt" && (
            <>
              <TextField control={control} name="issuer" label={t("providers.issuer")} mono placeholder="https://auth.example.com" />
              <TextField control={control} name="audience" label={t("providers.audience")} description={t("form.listNote")} mono />
              <ChoiceField
                control={control}
                name="jwksSource"
                label={t("providers.keys")}
                items={[
                  { value: "jwks_url", label: t("providers.jwksURL") },
                  { value: "oidc", label: t("providers.oidc") },
                ]}
              />
              {jwksSource === "jwks_url" && <TextField control={control} name="jwksURL" label={t("providers.jwksURL")} mono placeholder="https://auth.example.com/.well-known/jwks.json" />}
            </>
          )}
          {kind === "ward" && (
            <>
              <TextField control={control} name="issuer" label={t("providers.issuer")} description={t("providers.wardIssuerNote")} mono placeholder="https://auth.example.com" />
              <TextField control={control} name="apps" label={t("providers.apps")} description={t("providers.appsNote")} mono />
              <TextField control={control} name="jwksURL" label={t("providers.jwksURL")} description={t("providers.wardJWKSNote")} mono />
            </>
          )}
          {kind === "api_key" && (
            <>
              <div className="grid gap-5 sm:grid-cols-2">
                <TextField control={control} name="prefix" label={t("providers.prefix")} mono placeholder="agt" />
                <TextField control={control} name="header" label={t("providers.header")} mono placeholder="X-API-Key" />
              </div>
              <SwitchField control={control} name="bearer" label={t("providers.bearer")} />
              <TextField control={control} name="storeURL" label={t("providers.storeURL")} description={t("providers.storeURLNote")} mono placeholder="http://agents:8080/internal/api-keys/{id}" />
              {storeURL && <TextField control={control} name="storeToken" label={t("providers.storeToken")} description={t("providers.referenceNote")} mono placeholder="${AGENTS_STORE_TOKEN}" />}
              <TextField control={control} name="cacheTTL" label={t("providers.cacheTTL")} mono placeholder="1m" className="sm:max-w-xs" />
              <p className="text-sm text-muted-foreground">{t("providers.listedKeys", { count: listedKeys })}</p>
            </>
          )}
          {kind === "hmac" && (
            <div className="flex flex-col gap-3">
              {hmacKeys.fields.map((f, i) => (
                <div key={f.id} className="grid grid-cols-[1fr_auto] items-start gap-2 sm:grid-cols-[1fr_1.4fr_1fr_auto]">
                  <TextField control={control} name={`hmacKeys.${i}.id`} label={i === 0 ? t("providers.keyID") : undefined} ariaLabel={t("providers.keyID")} mono />
                  <TextField control={control} name={`hmacKeys.${i}.secret`} label={i === 0 ? t("providers.secret") : undefined} ariaLabel={t("providers.secret")} mono placeholder="${HMAC_SECRET}" className="max-sm:col-start-1" />
                  <TextField control={control} name={`hmacKeys.${i}.subject`} label={i === 0 ? t("providers.subject") : undefined} ariaLabel={t("providers.subject")} mono className="max-sm:col-start-1" />
                  <Button type="button" variant="ghost" size="icon" className={i === 0 ? "mt-6 max-sm:row-start-1 max-sm:col-start-2" : "max-sm:row-start-1 max-sm:col-start-2"} aria-label={t("common.remove")} onClick={() => hmacKeys.remove(i)}>
                    <X />
                  </Button>
                </div>
              ))}
              <Button type="button" variant="outline" size="sm" className="w-fit" onClick={() => hmacKeys.append({ id: "", secret: "", subject: "" })}>
                <Plus data-icon="inline-start" />
                {t("providers.addKey")}
              </Button>
              <p className="text-xs text-muted-foreground">{t("providers.hmacNote")}</p>
            </div>
          )}
          {kind === "mtls" && <TextField control={control} name="allow" label={t("providers.allow")} description={t("providers.allowNote")} mono placeholder="dns:*.internal" />}
        </FieldGroup>
      </Row>
    </Settings>
  );
}

export const providerForm: FormDef<ProviderValues> = {
  schema,
  values,
  patch,
  Fields: ProviderFields,
  fields: {
    name: "name",
    "jwt.issuer": "issuer",
    "ward.issuer": "issuer",
    "jwt.audience": "audience",
    "jwt.jwks_url": "jwksURL",
    "ward.jwks_url": "jwksURL",
    "ward.apps": "apps",
    "api_key.prefix": "prefix",
    "api_key.header": "header",
    "api_key.store.url": "storeURL",
    "api_key.store.token": "storeToken",
    "api_key.cache_ttl": "cacheTTL",
    "hmac.keys": "hmacKeys",
    "mtls.allow": "allow",
  },
};
