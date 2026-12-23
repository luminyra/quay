import { Row, Settings } from "@luminyra/console/section";
import { Button } from "@luminyra/console/ui/button";
import { FieldGroup } from "@luminyra/console/ui/field";
import type { TFunction } from "i18next";
import { Plus, X } from "lucide-react";
import { useFieldArray, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { ChoiceField, SelectField, SwitchField, TextField } from "@/components/fields";
import { compact, get, mergeRows, num, objs, type Obj, str } from "@/lib/spec";

import type { FormDef, FormProps } from "./form-def";
import { duration, nameField, number } from "./validators";

const policies = ["round_robin", "random", "least_request", "peak_ewma", "ring_hash"] as const;

const schema = (t: TFunction) =>
  z.object({
    name: nameField(t),
    protocol: z.enum(["http1", "h2", "h2c"]),
    tls: z.boolean(),
    serverName: z.string().trim(),
    source: z.enum(["endpoints", "discovery"]),
    endpoints: z.array(z.object({ address: z.string().trim(), weight: number(t), zone: z.string().trim() })),
    discoverer: z.string().trim(),
    service: z.string().trim(),
    health: z.boolean(),
    healthType: z.enum(["http", "grpc"]),
    healthPath: z.string().trim(),
    healthService: z.string().trim(),
    healthInterval: duration(t),
    healthTimeout: duration(t),
    policy: z.string(),
    hashHeader: z.string().trim(),
    maxRequests: number(t),
  });

export type ClusterValues = z.output<ReturnType<typeof schema>>;

function values(s: Obj): ClusterValues {
  const protocol = str(s, "protocol");
  return {
    name: str(s, "name"),
    protocol: protocol === "h2" || protocol === "h2c" ? protocol : "http1",
    tls: get(s, "tls") === true,
    serverName: str(s, "server_name"),
    source: get(s, "discovery") !== undefined ? "discovery" : "endpoints",
    endpoints: objs(s, "endpoints").map((e) => ({ address: String(e.address ?? ""), weight: e.weight === undefined ? "" : String(e.weight), zone: String(e.zone ?? "") })),
    discoverer: str(s, "discovery.discoverer"),
    service: str(s, "discovery.service"),
    health: get(s, "health_check") !== undefined,
    healthType: str(s, "health_check.type") === "grpc" ? "grpc" : "http",
    healthPath: str(s, "health_check.path"),
    healthService: str(s, "health_check.service"),
    healthInterval: str(s, "health_check.interval"),
    healthTimeout: str(s, "health_check.timeout"),
    policy: str(s, "load_balancing.policy"),
    hashHeader: str(s, "load_balancing.hash_header"),
    maxRequests: str(s, "max_requests"),
  };
}

function patch(v: ClusterValues, s: Obj): Record<string, unknown> {
  const out: Record<string, unknown> = {
    name: v.name,
    protocol: v.protocol === "http1" && !get(s, "protocol") ? undefined : v.protocol,
    tls: v.protocol === "http1" && v.tls ? true : undefined,
    server_name: v.serverName,
    endpoints: v.source === "endpoints" ? mergeRows(objs(s, "endpoints"), v.endpoints.filter((e) => e.address).map((e) => compact({ address: e.address, weight: num(e.weight), zone: e.zone })), "address") : undefined,
    "discovery.discoverer": v.source === "discovery" ? v.discoverer : undefined,
    "discovery.service": v.source === "discovery" ? v.service : undefined,
    "load_balancing.policy": v.policy === "round_robin" && !get(s, "load_balancing.policy") ? undefined : v.policy,
    "load_balancing.hash_header": v.policy === "ring_hash" ? v.hashHeader : undefined,
    max_requests: num(v.maxRequests),
  };
  if (!v.health) {
    out.health_check = undefined;
  } else {
    Object.assign(out, {
      "health_check.type": v.healthType,
      "health_check.path": v.healthType === "http" ? v.healthPath : undefined,
      "health_check.service": v.healthType === "grpc" ? v.healthService : undefined,
      "health_check.interval": v.healthInterval,
      "health_check.timeout": v.healthTimeout,
    });
  }
  return out;
}

function ClusterFields({ control, creating }: FormProps<ClusterValues>) {
  const { t } = useTranslation();
  const [protocol, source, health, healthType, policy] = useWatch({ control, name: ["protocol", "source", "health", "healthType", "policy"] });
  const endpoints = useFieldArray({ control, name: "endpoints" });
  return (
    <Settings>
      <Row title={t("clusters.connection")} description={t("clusters.connectionNote")}>
        <FieldGroup className="gap-5">
          {creating && <TextField control={control} name="name" label={t("common.name")} description={t("form.nameNote")} mono placeholder="orders" />}
          <ChoiceField
            control={control}
            name="protocol"
            label={t("clusters.protocol")}
            description={t(`clusters.protocols.${protocol}`)}
            items={[
              { value: "http1", label: "HTTP/1.1" },
              { value: "h2", label: "h2" },
              { value: "h2c", label: "h2c" },
            ]}
          />
          {protocol === "http1" && <SwitchField control={control} name="tls" label={t("clusters.tls")} />}
          <TextField control={control} name="serverName" label={t("clusters.serverName")} description={t("clusters.serverNameNote")} mono className="sm:max-w-md" />
        </FieldGroup>
      </Row>

      <Row title={t("clusters.endpoints")} description={t("clusters.endpointsNote")}>
        <FieldGroup className="gap-5">
          <ChoiceField
            control={control}
            name="source"
            label={t("clusters.source")}
            items={[
              { value: "endpoints", label: t("clusters.static") },
              { value: "discovery", label: t("clusters.discovery") },
            ]}
          />
          {source === "endpoints" ? (
            <div className="flex flex-col gap-3">
              {endpoints.fields.map((f, i) => (
                <div key={f.id} className="grid grid-cols-[1fr_5rem_auto] items-start gap-2 sm:grid-cols-[1fr_6rem_8rem_auto]">
                  <TextField control={control} name={`endpoints.${i}.address`} label={i === 0 ? t("clusters.address") : undefined} ariaLabel={t("clusters.address")} mono placeholder="10.0.0.1:8080" />
                  <TextField control={control} name={`endpoints.${i}.weight`} label={i === 0 ? t("routes.weight") : undefined} ariaLabel={t("routes.weight")} mono placeholder="1" />
                  <TextField control={control} name={`endpoints.${i}.zone`} label={i === 0 ? t("clusters.zone") : undefined} ariaLabel={t("clusters.zone")} mono className="max-sm:hidden" />
                  <Button type="button" variant="ghost" size="icon" className={i === 0 ? "mt-7" : ""} aria-label={t("common.remove")} onClick={() => endpoints.remove(i)}>
                    <X />
                  </Button>
                </div>
              ))}
              <Button type="button" variant="outline" size="sm" className="w-fit" onClick={() => endpoints.append({ address: "", weight: "", zone: "" })}>
                <Plus data-icon="inline-start" />
                {t("clusters.addEndpoint")}
              </Button>
            </div>
          ) : (
            <div className="grid gap-5 sm:grid-cols-2">
              <TextField control={control} name="discoverer" label={t("clusters.discoverer")} description={t("clusters.discovererNote")} mono placeholder="consul" />
              <TextField control={control} name="service" label={t("clusters.service")} mono placeholder="orders" />
            </div>
          )}
        </FieldGroup>
      </Row>

      <Row title={t("clusters.health")} description={t("clusters.healthNote")}>
        <FieldGroup className="gap-5">
          <SwitchField control={control} name="health" label={t("clusters.healthOn")} />
          {health && (
            <>
              <div className="grid gap-5 sm:grid-cols-[auto_1fr] sm:items-start">
                <ChoiceField
                  control={control}
                  name="healthType"
                  label={t("clusters.healthType")}
                  items={[
                    { value: "http", label: "HTTP" },
                    { value: "grpc", label: "gRPC" },
                  ]}
                />
                {healthType === "http" ? <TextField control={control} name="healthPath" label={t("clusters.healthPath")} mono placeholder="/healthz" /> : <TextField control={control} name="healthService" label={t("clusters.healthService")} description={t("clusters.healthServiceNote")} mono />}
              </div>
              <div className="grid gap-5 sm:grid-cols-2">
                <TextField control={control} name="healthInterval" label={t("clusters.interval")} mono placeholder="10s" />
                <TextField control={control} name="healthTimeout" label={t("clusters.timeout")} mono placeholder="2s" />
              </div>
            </>
          )}
        </FieldGroup>
      </Row>

      <Row title={t("clusters.balancing")} description={t("clusters.balancingNote")}>
        <div className="grid gap-5 sm:grid-cols-2">
          <SelectField control={control} name="policy" label={t("clusters.policy")} items={policies.map((p) => ({ value: p, label: t(`clusters.policies.${p}`) }))} placeholder={t("clusters.policies.round_robin")} />
          {policy === "ring_hash" && <TextField control={control} name="hashHeader" label={t("clusters.hashHeader")} mono placeholder="X-User-Id" />}
          <TextField control={control} name="maxRequests" label={t("clusters.maxRequests")} description={t("clusters.maxRequestsNote")} mono />
        </div>
      </Row>
    </Settings>
  );
}

export const clusterForm: FormDef<ClusterValues> = {
  schema,
  values,
  patch,
  Fields: ClusterFields,
  fields: {
    name: "name",
    protocol: "protocol",
    tls: "tls",
    server_name: "serverName",
    endpoints: "source",
    discovery: "discoverer",
    "discovery.service": "service",
    health_check: "healthType",
    "health_check.path": "healthPath",
    "health_check.interval": "healthInterval",
    "health_check.timeout": "healthTimeout",
    load_balancing: "policy",
    max_requests: "maxRequests",
  },
};
