import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound, LogIn } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { ErrorAlert } from "@/components/error-alert";
import { FormField } from "@/components/form-field";
import { PassPage } from "@/components/pass-page";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel, FieldSeparator } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";

const schema = z.object({ token: z.string().trim().min(1), remember: z.boolean() });

// Login signs in at ward when the control plane names one, or with a
// control plane key, which every control plane takes.
export function Login({ ward, wardLoading, error, pending, onKey, onWard }: { ward: { issuer: string } | null; wardLoading: boolean; error?: string; pending: boolean; onKey: (v: { token: string; remember: boolean }) => void; onWard: () => void }) {
  const { t } = useTranslation();
  const [keyOpen, setKeyOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(schema), defaultValues: { token: "", remember: false } });
  const showKey = !ward || keyOpen;
  return (
    <PassPage title={t("login.title")}>
      <div>
        <h1 className="text-title">{t("login.title")}</h1>
        <p className="mt-1.5 text-sm text-muted-foreground">{ward ? t("login.wardHint") : t("login.keyHint")}</p>
      </div>
      <div className="flex w-full flex-col gap-5">
        {wardLoading ? (
          <Skeleton className="h-9 w-full" />
        ) : (
          ward && (
            <Button size="lg" disabled={pending} onClick={onWard}>
              {pending && !keyOpen ? <Spinner data-icon="inline-start" /> : <LogIn data-icon="inline-start" />}
              {t("login.withWard")}
            </Button>
          )
        )}
        {!showKey && <ErrorAlert error={error} />}
        {ward && <FieldSeparator className="**:data-[slot=field-separator-content]:bg-card">{t("login.or")}</FieldSeparator>}
        {showKey ? (
          <form noValidate onSubmit={form.handleSubmit(onKey)}>
            <FieldGroup className="gap-5">
              <FormField control={form.control} name="token" label={t("login.key")} description={t("login.keyNote")}>
                {(field) => <Input {...field} type="password" autoComplete="current-password" autoFocus={!ward || keyOpen} placeholder="qcp_…" />}
              </FormField>
              <FormField control={form.control} name="remember">
                {({ value, onChange, id }) => (
                  <Field orientation="horizontal">
                    <Switch id={id} checked={value} onCheckedChange={onChange} />
                    <FieldLabel htmlFor={id}>{t("login.remember")}</FieldLabel>
                  </Field>
                )}
              </FormField>
              <ErrorAlert error={error} />
              <Button type="submit" variant={ward ? "outline" : "default"} disabled={pending}>
                {pending ? <Spinner data-icon="inline-start" /> : <KeyRound data-icon="inline-start" />}
                {t("login.withKey")}
              </Button>
            </FieldGroup>
          </form>
        ) : (
          <Button variant="outline" onClick={() => setKeyOpen(true)}>
            <KeyRound data-icon="inline-start" />
            {t("login.useKey")}
          </Button>
        )}
      </div>
    </PassPage>
  );
}
