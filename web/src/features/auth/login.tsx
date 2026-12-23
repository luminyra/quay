import { zodResolver } from "@hookform/resolvers/zod";
import { FormField } from "@luminyra/console/form-field";
import { entryButton, entryInput, entryOther, EntryPage } from "@luminyra/console/entry-page";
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
    <EntryPage title={t("login.title")} hint={ward ? t("login.wardHint") : t("login.keyHint")} error={error}>
      <div className="flex w-full flex-col gap-5">
        {wardLoading ? (
          <Skeleton className="h-11 w-full rounded-lg" />
        ) : (
          ward && (
            <Button className={entryButton} disabled={pending} onClick={onWard}>
              {pending && !keyOpen ? <Spinner data-icon="inline-start" /> : <LogIn data-icon="inline-start" />}
              {t("login.withWard")}
            </Button>
          )
        )}
        {showKey ? (
          <form noValidate onSubmit={form.handleSubmit(onKey)}>
            <FieldGroup className="gap-5">
              <FormField control={form.control} name="token" label={t("login.key")} description={t("login.keyNote")}>
                {(field) => <Input {...field} className={entryInput} type="password" autoComplete="current-password" autoFocus={!ward || keyOpen} placeholder="qcp_…" />}
              </FormField>
              <FormField control={form.control} name="remember">
                {({ value, onChange, id }) => (
                  <Field orientation="horizontal">
                    <Switch id={id} checked={value} onCheckedChange={onChange} />
                    <FieldLabel htmlFor={id}>{t("login.remember")}</FieldLabel>
                  </Field>
                )}
              </FormField>
              <Button type="submit" variant={ward ? "outline" : "default"} className={ward ? entryOther : entryButton} disabled={pending}>
                {pending ? <Spinner data-icon="inline-start" /> : <KeyRound data-icon="inline-start" />}
                {t("login.withKey")}
              </Button>
            </FieldGroup>
          </form>
        ) : (
          <Button variant="outline" className={entryOther} onClick={() => setKeyOpen(true)}>
            <KeyRound data-icon="inline-start" />
            {t("login.useKey")}
          </Button>
        )}
      </div>
    </EntryPage>
  );
}
