import { zodResolver } from "@hookform/resolvers/zod";
import { KeyRound, LogIn } from "lucide-react";
import { motion } from "motion/react";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";

import { ErrorAlert } from "@/components/error-alert";
import { FormField } from "@/components/form-field";
import { Logo } from "@/components/logo";
import { ease } from "@/components/motion";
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
    <div className="grid min-h-svh lg:grid-cols-[1.1fr_1fr]">
      <title>{`${t("login.title")} · quay`}</title>
      <aside className="relative hidden overflow-hidden bg-[#f6e6c6] lg:block" aria-hidden="true">
        <motion.img src={`${import.meta.env.BASE_URL}cover.webp`} alt="" className="absolute inset-0 size-full object-cover" initial={{ opacity: 0, scale: 1.04 }} animate={{ opacity: 1, scale: 1 }} transition={{ duration: 0.9, ease }} />
        <div className="absolute inset-x-0 bottom-0 bg-gradient-to-t from-[#1c2136]/70 to-transparent p-10 pt-32 text-white">
          <p className="text-title">quay</p>
          <p className="mt-1 max-w-sm text-[15px] text-white/90">{t("login.pitch")}</p>
        </div>
      </aside>
      <div className="flex items-center justify-center px-4 py-10">
        <motion.div initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.24 }} className="flex w-full max-w-sm flex-col gap-6">
          <div className="flex flex-col items-start gap-4">
            <Logo className="size-10" />
            <div>
              <h1 className="text-title">{t("login.title")}</h1>
              <p className="mt-1 text-sm text-muted-foreground">{ward ? t("login.wardHint") : t("login.keyHint")}</p>
            </div>
          </div>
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
          {ward && <FieldSeparator>{t("login.or")}</FieldSeparator>}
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
        </motion.div>
      </div>
    </div>
  );
}
