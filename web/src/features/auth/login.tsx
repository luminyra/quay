import { zodResolver } from "@hookform/resolvers/zod";
import { ErrorAlert } from "@luminyra/console/error-alert";
import { FormField } from "@luminyra/console/form-field";
import { passButton, passError, passForm, passInput, passOther, PassPage } from "@luminyra/console/pass-page";
import { Button } from "@luminyra/console/ui/button";
import { Field, FieldGroup, FieldLabel } from "@luminyra/console/ui/field";
import { Input } from "@luminyra/console/ui/input";
import { Skeleton } from "@luminyra/console/ui/skeleton";
import { Spinner } from "@luminyra/console/ui/spinner";
import { Switch } from "@luminyra/console/ui/switch";
import { KeyRound, LogIn } from "lucide-react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

const schema = z.object({ token: z.string().trim().min(1), remember: z.boolean() });

// Login signs in at ward when the control plane names one, or with a
// control plane key, which every control plane takes.
export function Login({ ward, wardLoading, error, pending, onKey, onWard }: { ward: { issuer: string } | null; wardLoading: boolean; error?: string; pending: boolean; onKey: (v: { token: string; remember: boolean }) => void; onWard: () => void }) {
  const { t } = useTranslation();
  const [keyOpen, setKeyOpen] = useState(false);
  const form = useForm({ resolver: zodResolver(schema), defaultValues: { token: "", remember: false } });
  const showKey = !ward || keyOpen;
  return (
    <PassPage title={t("login.title")} hint={ward ? t("login.wardHint") : t("login.keyHint")}>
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
