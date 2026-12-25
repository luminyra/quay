import "@/zod";
import { defineModule, SessionGate, useHost } from "@luminyra/console/embed";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { type AnyRouter, RouterProvider } from "@tanstack/react-router";
import type { ReactNode } from "react";

import { allows, SessionContext, useSession } from "@/context/session";
import { Home } from "@/features/embed/home";
import { texts } from "@/i18n";
import { connect, settled, whoami } from "@/lib/api";
import { product, queryClient } from "@/own";
import { makeRouter } from "@/router";

// The console as a part of another page, bridge's. App (app.tsx) is its
// counterpart where the console stands alone: here the page signed the
// operator in at ward, no key is asked for or read, and the control plane only
// says who that is. Its pages are of the platform, and of no app.

function Session({ children }: { children: ReactNode }) {
  const host = useHost();
  const who = useQuery({ queryKey: ["me", "host"], queryFn: whoami, staleTime: Infinity });
  return <SessionGate query={who}>{(me) => <SessionContext value={{ config: settled(), me, can: (role) => allows(me.role, role), signOut: host!.signOut }}>{children}</SessionContext>}</SessionGate>;
}

function View({ router }: { router: AnyRouter }) {
  const session = useSession();
  const queryClient = useQueryClient();
  return <RouterProvider router={router} context={{ session, queryClient }} />;
}

export default defineModule({ product, texts, connect, client: queryClient, router: makeRouter, Session, View, Home });
