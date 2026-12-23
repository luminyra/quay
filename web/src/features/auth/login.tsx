import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound, LogIn } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { ErrorAlert } from "@/components/error-alert";
import { FormField } from "@/components/form-field";
import { passButton, passError, passForm, passHint, passInput, passOther, PassPage } from "@/components/pass-page";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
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
        <h1 className="text-title md:text-[2.75rem] md:leading-tight">{t("login.title")}</h1>
        <p className={`mt-2 ${passHint}`}>{ward ? t("login.wardHint") : t("login.keyHint")}</p>
      </div>
      <div className={`flex flex-col gap-5 ${passForm}`}>
        {wardLoading ? (
          <Skeleton className="h-13 w-full rounded-xl bg-white/20" />
        ) : (
          ward && (
            <Button className={passButton} disabled={pending} onClick={onWard}>
              {pending && !keyOpen ? <Spinner data-icon="inline-start" /> : <LogIn data-icon="inline-start" />}
              {t("login.withWard")}
            </Button>
          )
        )}
        {!showKey && <ErrorAlert error={error} className={passError} />}
        {showKey ? (
          <form noValidate onSubmit={form.handleSubmit(onKey)}>
            <FieldGroup className="gap-5">
              <FormField control={form.control} name="token" label={t("login.key")} description={t("login.keyNote")}>
                {(field) => <Input {...field} className={passInput} type="password" autoComplete="current-password" autoFocus={!ward || keyOpen} placeholder="qcp_…" />}
              </FormField>
              <FormField control={form.control} name="remember">
                {({ value, onChange, id }) => (
                  <Field orientation="horizontal">
                    <Switch id={id} checked={value} onCheckedChange={onChange} />
                    <FieldLabel htmlFor={id}>{t("login.remember")}</FieldLabel>
                  </Field>
                )}
              </FormField>
              <ErrorAlert error={error} className={passError} />
              <Button type="submit" variant={ward ? "outline" : "default"} className={ward ? passOther : passButton} disabled={pending}>
                {pending ? <Spinner data-icon="inline-start" /> : <KeyRound data-icon="inline-start" />}
                {t("login.withKey")}
              </Button>
            </FieldGroup>
          </form>
        ) : (
          <Button variant="outline" className={passOther} onClick={() => setKeyOpen(true)}>
            <KeyRound data-icon="inline-start" />
            {t("login.useKey")}
          </Button>
        )}
      </div>
    </PassPage>
  );
}
