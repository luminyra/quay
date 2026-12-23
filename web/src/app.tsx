import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { LogOut } from "lucide-react";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { ErrorAlert } from "@/components/error-alert";
import { passButton, passHint, PassPage } from "@/components/pass-page";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { allows, type Credential, forgetCredential, replaceCredential, saveCredential, savedCredential, type Session, SessionContext, signedOut } from "@/context/session";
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

// signInHash is the address of the sign-in page itself, for a control plane
// key where ward would otherwise take over: <console>/#/sign-in.
const signInHash = "#/sign-in";

// App reads config.json, finishes a sign-in at ward, checks the
// credential kept from earlier in the tab, and shows the console to whoever
// it belongs to. Without a credential it goes straight to ward; its own
// sign-in page shows only when there is no ward, when signing in failed,
// after signing out and at signInHash.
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
      signedOut.clear();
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
      signedOut.clear();
      if (window.location.hash === signInHash) window.location.hash = "#/";
      current = c;
      queryClient.setQueryData(["me", token], who);
      setCred(c);
      keyLogin.reset();
    },
  });
  const wardLogin = useMutation({ meta: { inline: true }, mutationFn: () => signIn(login.data!.ward!) });

  // A page load that ward sent back is not sent there again unless the
  // sign-in worked: a control plane that refuses ward's tokens would
  // otherwise bounce the browser between the two for ever.
  const worked = useRef(false);
  if (me.isSuccess) worked.current = true;
  const leave = !cred && !!login.data?.ward && !signedOut.get() && window.location.hash !== signInHash && (!returned || worked.current) && !wardLogin.isError;
  const { mutate: goToWard, isIdle } = wardLogin;
  useEffect(() => {
    if (leave && isIdle) goToWard();
  }, [leave, isIdle, goToWard]);

  const signOut = async () => {
    const c = current;
    signedOut.set();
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
  if (leave) return <div className="min-h-svh bg-field" role="status" aria-label={t("login.leaving")} />;
  if (!cred && login.isPending) return <Booting />;
  if (!cred || me.isError) {
    // Ward signed the user in, and the control plane then refused the token.
    const refused = !cred && back.isSuccess && !worked.current && !signedOut.get();
    const failure = keyLogin.error ?? wardLogin.error ?? back.error ?? (cred ? me.error : null);
    return (
      <Suspense fallback={null}>
        <Login
          ward={login.data?.ward ?? null}
          wardLoading={login.isPending}
          pending={keyLogin.isPending || wardLogin.isPending}
          error={refused && !failure ? t("login.rejected") : failure ? (failure instanceof ApiError && failure.status === 401 ? t("login.rejected") : back.error === failure ? t("login.callbackFailed", { reason: failure.message }) : failure.message) : undefined}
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
    <PassPage title={t("noRole.title")}>
      <div>
        <h1 className="text-title md:text-[2.75rem] md:leading-tight">{t("noRole.title")}</h1>
        <p className={`mt-3 ${passHint}`}>{t("noRole.description")}</p>
        <p className={`mt-3 text-sm ${passHint}`}>{message}</p>
      </div>
      <Button className={passButton} onClick={onSignOut}>
        <LogOut data-icon="inline-start" />
        {t("noRole.signOut")}
      </Button>
    </PassPage>
  );
}

// Booting stands in for the shell while the configuration and a saved
// credential are checked.
function Booting() {
  const { t } = useTranslation();
  return (
    <div className="grid min-h-svh bg-sidebar max-md:grid-rows-[4rem_1fr] md:grid-cols-[18rem_1fr]" role="status" aria-label={t("common.loading")}>
      <div className="hidden flex-col gap-4 px-7 py-5 md:flex">
        <Skeleton className="mb-4 h-7 w-24 bg-on-field/15" />
        {Array.from({ length: 8 }, (_, i) => (
          <Skeleton key={i} className="h-5 w-36 bg-on-field/15" />
        ))}
      </div>
      <div className="bg-background max-md:row-start-2 md:torn">
        <div className="mx-auto w-full max-w-[82rem] p-4 sm:p-6 lg:px-12 lg:pt-20">
        <Skeleton className="h-64 rounded-3xl bg-ticket" />
        <div className="mt-6 grid grid-cols-2 gap-3 lg:grid-cols-4">
          {Array.from({ length: 4 }, (_, i) => (
            <Skeleton key={i} className="h-24" />
          ))}
        </div>
        <Skeleton className="mt-4 h-56" />
        </div>
      </div>
    </div>
  );
}
