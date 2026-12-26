import { NotFound } from "@luminyra/console/not-found";
import type { RouterPlace } from "@luminyra/console/embed";
import { record, scrolls, withRecords } from "@luminyra/console/records";
import type { QueryClient } from "@tanstack/react-query";
import { type AnyRouter, createRootRouteWithContext, createRoute, createRouter, lazyRouteComponent, redirect } from "@tanstack/react-router";
import { z } from "zod";

import { AuthenticatedLayout } from "@/components/layout/authenticated-layout";
import type { Session } from "@/context/session";
import type { Asking } from "@/features/resources/form-def";
import { auditKinds, newName } from "@/lib/kinds";

interface RouterContext {
  session: Session;
  queryClient: QueryClient;
}

// Routes live in the URL's hash, so any static host serves one file for
// every page, and ward's redirect back to the console's address keeps its
// query to itself. Each page is its own chunk, loaded when first opened.

const rootRoute = createRootRouteWithContext<RouterContext>()({
  component: AuthenticatedLayout,
  notFoundComponent: NotFound,
});

const overviewRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: lazyRouteComponent(() => import("@/features/overview"), "Overview"),
});

// Each kind of resource has a list and a page per resource, its editor;
// only editors open the editor of a new one.
const editorsOnly = ({ context, params }: { context: RouterContext; params: { name: string } }) => {
  if (params.name === newName && !context.session.can("editor")) throw redirect({ to: "/", replace: true });
};

const routesRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/routes",
  component: withRecords(lazyRouteComponent(() => import("@/features/resources/routes"), "RoutesPage")),
});

const routeRoute = createRoute({
  getParentRoute: () => routesRoute,
  path: "$name",
  // A new route may begin with what the link to it knew.
  validateSearch: (s: Record<string, unknown>): Asking => Object.fromEntries((["host", "path", "cluster"] as const).filter((k) => typeof s[k] === "string" && s[k]).map((k) => [k, s[k]])),
  beforeLoad: editorsOnly,
  ...record(lazyRouteComponent(() => import("@/features/resources/pages"), "RoutePage")),
});

const clustersRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/clusters",
  component: withRecords(lazyRouteComponent(() => import("@/features/resources/lists"), "ClustersList")),
});

const clusterRoute = createRoute({
  getParentRoute: () => clustersRoute,
  path: "$name",
  beforeLoad: editorsOnly,
  ...record(lazyRouteComponent(() => import("@/features/resources/pages"), "ClusterPage")),
});

const providersRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/providers",
  component: withRecords(lazyRouteComponent(() => import("@/features/resources/lists"), "ProvidersList")),
});

const providerRoute = createRoute({
  getParentRoute: () => providersRoute,
  path: "$name",
  beforeLoad: editorsOnly,
  ...record(lazyRouteComponent(() => import("@/features/resources/pages"), "ProviderPage")),
});

const draftRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/draft",
  component: lazyRouteComponent(() => import("@/features/draft"), "DraftPage"),
});

const revisionsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/revisions",
  component: withRecords(lazyRouteComponent(() => import("@/features/revisions"), "Revisions")),
});

const revisionRoute = createRoute({
  getParentRoute: () => revisionsRoute,
  path: "$number",
  ...record(lazyRouteComponent(() => import("@/features/revisions/revision-detail"), "RevisionDetail")),
});

const gatewaysRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/gateways",
  component: lazyRouteComponent(() => import("@/features/gateways"), "Gateways"),
});

// The filters of a list are in its address. One that makes no sense, as in
// a link typed by hand, is left out.
const text = z.coerce.string().optional().catch(undefined);
const day = z.iso.date().optional().catch(undefined);

const auditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/audit",
  validateSearch: z.object({ actor: text, action: text, kind: z.enum(auditKinds).optional().catch(undefined), name: text, from: day, to: day }),
  component: lazyRouteComponent(() => import("@/features/audit"), "Audit"),
});

const routeTree = rootRoute.addChildren([overviewRoute, routesRoute.addChildren([routeRoute]), clustersRoute.addChildren([clusterRoute]), providersRoute.addChildren([providerRoute]), draftRoute, revisionsRoute.addChildren([revisionRoute]), gatewaysRoute, auditRoute]);

// makeRouter makes the router of these pages, for a history and the part of the
// address before them.
export const makeRouter = (at: RouterPlace) => {
  const router = createRouter({
    routeTree,
    ...at,
    // Whoever renders the router passes the session and query client.
    context: { session: undefined!, queryClient: undefined! },
    defaultPreload: "intent",
    scrollRestoration: scrolls((): AnyRouter => router),
  });
  return router;
};

export type Router = ReturnType<typeof makeRouter>;

declare module "@tanstack/react-router" {
  interface Register {
    router: Router;
  }
}
