import { createContext, useContext } from "react";

import { type ConsoleConfig, type Me, type Role, roles } from "@/lib/api";
import type { WardTokens } from "@/lib/ward";

// Session is who signed in to which control plane, and what their role
// lets them do.
export interface Session {
  config: ConsoleConfig;
  me: Me;
  can: (role: Role) => boolean;
  signOut: () => void;
}

export const SessionContext = createContext<Session | null>(null);

export function useSession(): Session {
  const session = useContext(SessionContext);
  if (!session) throw new Error("useSession must be used within a signed-in console");
  return session;
}

// allows says whether a role covers another: viewer < editor < publisher.
export function allows(have: Role, need: Role): boolean {
  return roles.indexOf(have) >= roles.indexOf(need);
}

// Credential is how the console signs its requests: a control plane key,
// or ward's tokens.
export type Credential = { kind: "key"; token: string } | ({ kind: "ward" } & WardTokens);

const storageKey = "quay.credential";

// Signing out leaves a mark for the tab, so that the console shows its own
// page then instead of going straight back to ward.
const signedOutKey = "quay.signed-out";

export const signedOut = {
  get: () => sessionStorage.getItem(signedOutKey) !== null,
  set: () => sessionStorage.setItem(signedOutKey, "1"),
  clear: () => sessionStorage.removeItem(signedOutKey),
};

// Ward's tokens stay in sessionStorage, for the tab's life; a key may be
// remembered in localStorage when asked.
export function savedCredential(): Credential | null {
  const raw = sessionStorage.getItem(storageKey) ?? localStorage.getItem(storageKey);
  if (!raw) return null;
  try {
    const c = JSON.parse(raw) as Credential;
    return c.kind === "key" || c.kind === "ward" ? c : null;
  } catch {
    return null;
  }
}

export function saveCredential(c: Credential, remember = false) {
  forgetCredential();
  (remember && c.kind === "key" ? localStorage : sessionStorage).setItem(storageKey, JSON.stringify(c));
}

// replaceCredential stores refreshed tokens where the old ones were.
export function replaceCredential(c: Credential) {
  (localStorage.getItem(storageKey) ? localStorage : sessionStorage).setItem(storageKey, JSON.stringify(c));
}

export function forgetCredential() {
  sessionStorage.removeItem(storageKey);
  localStorage.removeItem(storageKey);
}
