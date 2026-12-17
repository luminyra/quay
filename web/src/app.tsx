import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { LogOut, ShieldX } from "lucide-react";
import { lazy, Suspense, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";

import { ErrorAlert } from "@/components/error-alert";
import { Logo } from "@/components/logo";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { allows, type Credential, forgetCredential, replaceCredential, saveCredential, savedCredential, type Session, SessionContext } from "@/context/session";
import { api, ApiError, config as loadConfig, type LoginInfo, type Me, request, setBearer } from "@/lib/api";
import { needsRefresh } from "@/lib/oidc";
import { callback, finish, refresh, signIn, signOutURL } from "@/lib/ward";
import { router } from "@/router";

// The sign-in page is its own chunk; a saved credential never loads it.
const Login = lazy(() => import("@/features/auth/login").then((m) => ({ default: m.Login })));

// The credential every request is signed with. Ward's access token is
// refreshed a minute before it expires, once however many requests wait.
let current: Credential | null = null;
let refreshing: Promise<string> | null = null;

async function bearer(): Promise<string> {
  const c = current;
  if (!c) return "";
  if (c.kind === "key") return c.token;
  if (!needsRefresh(c, Date.now())) return c.access_token;
  refreshing ??= refresh(c)
    .then((t) => {
      current = { kind: "ward", ...t };
      replaceCredential(current);
      return t.access_token;
    })
    .catch((e: Error) => {
      throw new ApiError(401, e.message);
    })
    .finally(() => {
      refreshing = null;
    });
  return refreshing;
}

// The query ward sent the browser back with, read once as the page loads.
const returned = callback();

// App reads config.json, finishes a sign-in at ward, checks the
// credential kept from earlier in the tab, and shows the console to whoever
// it belongs to, or the sign-in page.
export function App() {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const config = useQuery({ queryKey: ["config"], queryFn: loadConfig, staleTime: Infinity, retry: false });
  const login = useQuery({ queryKey: ["login"], queryFn: () => request<LoginInfo>("GET", "/v1/login", { token: "" }), enabled: config.isSuccess, staleTime: Infinity, retry: 1 });
  const [cred, setCred] = useState<Credential | null>(() => (current = returned ? null : savedCredential()));
  const back = useQuery({ queryKey: ["oidc-callback"], queryFn: () => finish(returned!), enabled: !!returned, staleTime: Infinity, gcTime: Infinity, retry: false });
  useEffect(() => {
    if (back.data) {
      const c: Credential = { kind: "ward", ...back.data };
      saveCredential(c);
      current = c;
      setCred(c);
    }
  }, [back.data]);
  useEffect(() => {
    setBearer(bearer, () => {
      forgetCredential();
      current = null;
      setCred(null);
    });
  }, []);
  const credKey = cred ? (cred.kind === "key" ? cred.token : cred.issuer + cred.client_id) : "";
  const me = useQuery({ queryKey: ["me", credKey], queryFn: () => api.get<Me>("/v1/me"), enabled: config.isSuccess && !!cred, staleTime: Infinity, retry: false });
  const keyLogin = useMutation({
    gcTime: 0,
    meta: { inline: true },
    mutationFn: async ({ token }: { token: string; remember: boolean }) => request<Me>("GET", "/v1/me", { token }),
    onSuccess: (who, { token, remember }) => {
      const c: Credential = { kind: "key", token };
      saveCredential(c, remember);
      current = c;
      queryClient.setQueryData(["me", token], who);
      setCred(c);
      keyLogin.reset();
    },
  });
  const wardLogin = useMutation({ meta: { inline: true }, mutationFn: () => signIn(login.data!.ward!) });

  const signOut = async () => {
    const c = current;
    forgetCredential();
    current = null;
    queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== "config" && q.queryKey[0] !== "login" });
    if (c?.kind === "ward") {
      const url = await signOutURL(c);
      if (url) {
        window.location.assign(url);
        return;
      }
    }
    void router.navigate({ to: "/" });
    keyLogin.reset();
    setCred(null);
  };

  if (config.isPending || back.isLoading) return <Booting />;
  if (config.isError) return <ErrorAlert error={config.error} className="mx-auto mt-24 max-w-md" />;
  if (cred && me.error instanceof ApiError && me.error.status === 403) return <NoRole message={me.error.message} onSignOut={() => void signOut()} />;
  if (!cred || me.isError) {
    const failure = keyLogin.error ?? wardLogin.error ?? back.error ?? (cred ? me.error : null);
    return (
      <Suspense fallback={null}>
        <Login
          ward={login.data?.ward ?? null}
          wardLoading={login.isPending}
          pending={keyLogin.isPending || wardLogin.isPending}
          error={failure ? (failure instanceof ApiError && failure.status === 401 ? t("login.rejected") : back.error === failure ? t("login.callbackFailed", { reason: failure.message }) : failure.message) : undefined}
          onKey={(v) => keyLogin.mutate(v)}
          onWard={() => wardLogin.mutate()}
        />
      </Suspense>
    );
  }
  if (me.isPending) return <Booting />;

  const session: Session = {
    config: config.data,
    me: me.data,
    can: (role) => allows(me.data.role, role),
    signOut: () => void signOut(),
  };
  return (
    <SessionContext value={session}>
      <RouterProvider router={router} context={{ session, queryClient }} />
    </SessionContext>
  );
}

// NoRole is what a ward user without a role in the control plane sees.
function NoRole({ message, onSignOut }: { message: string; onSignOut: () => void }) {
  const { t } = useTranslation();
  return (
    <div className="flex min-h-svh items-center justify-center px-4">
      <title>{`${t("noRole.title")} · quay`}</title>
      <div className="flex w-full max-w-md flex-col items-start gap-5">
        <Logo className="size-10" />
        <div className="flex items-start gap-3">
          <ShieldX className="mt-1 size-5 shrink-0 text-destructive" aria-hidden="true" />
          <div>
            <h1 className="text-title">{t("noRole.title")}</h1>
            <p className="mt-2 text-sm text-muted-foreground">{t("noRole.description")}</p>
            <p className="mt-2 text-xs text-muted-foreground">{message}</p>
          </div>
        </div>
        <Button onClick={onSignOut}>
          <LogOut data-icon="inline-start" />
          {t("noRole.signOut")}
        </Button>
      </div>
    </div>
  );
}

// Booting stands in for the shell while the configuration and a saved
// credential are checked.
function Booting() {
  const { t } = useTranslation();
  return (
    <div className="min-h-svh md:grid md:grid-cols-[16rem_1fr]" role="status" aria-label={t("common.loading")}>
      <div className="hidden flex-col gap-3 border-r bg-sidebar px-4 py-5 md:flex">
        <Skeleton className="mb-3 h-7 w-24" />
        {Array.from({ length: 7 }, (_, i) => (
          <Skeleton key={i} className="h-5 w-36" />
        ))}
      </div>
      <div className="mx-auto w-full max-w-6xl px-4 py-16 sm:px-8">
        <Skeleton className="h-7 w-48" />
        <Skeleton className="mt-2 h-4 w-80 max-w-full" />
        <div className="mt-6 grid grid-cols-2 gap-3 lg:grid-cols-4">
          {Array.from({ length: 4 }, (_, i) => (
            <Skeleton key={i} className="h-24" />
          ))}
        </div>
        <Skeleton className="mt-4 h-56" />
      </div>
    </div>
  );
}
