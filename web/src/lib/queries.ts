import { infiniteQueryOptions, queryOptions } from "@tanstack/react-query";

import { api, type AuditEntry, type Draft, type GatewayNode, type Item, type Kind, type Overview, type Page, type Revision } from "@/lib/api";

// The reads several pages share, cached under one key each. Every
// successful change invalidates the cache (see own.ts), so they are
// fresh after any edit.

export const overviewQuery = queryOptions({
  queryKey: ["overview"],
  queryFn: () => api.get<Overview>("/v1/overview"),
  refetchInterval: 15_000,
});

// resourcesQuery lists the draft's resources of a kind, with how each
// differs from the active revision; the removed ones come last in their
// kind's order, with the published spec.
export const resourcesQuery = (kind?: Kind) =>
  queryOptions({
    queryKey: ["resources", kind ?? "all"],
    queryFn: () => api.get<{ items: Item[] }>("/v1/resources", { kind }).then((r) => r.items ?? []),
  });

export const draftQuery = queryOptions({
  queryKey: ["draft"],
  queryFn: () => api.get<Draft>("/v1/draft"),
});

export const nodesQuery = queryOptions({
  queryKey: ["nodes"],
  queryFn: () => api.get<{ items: GatewayNode[]; active: number }>("/v1/nodes"),
  refetchInterval: 10_000,
});

export const recentRevisionsQuery = queryOptions({
  queryKey: ["revisions", "recent"],
  queryFn: () => api.get<Page<Revision>>("/v1/revisions", { limit: 6 }).then((r) => r.items ?? []),
  refetchInterval: 15_000,
});

// A revision never changes.
export const revisionQuery = (number: number) =>
  queryOptions({
    queryKey: ["revision", number],
    queryFn: () => api.get<Revision>(`/v1/revisions/${number}`),
    staleTime: Infinity,
  });

// AuditFilter is what the audit log is narrowed to; from and to are moments.
export interface AuditFilter {
  actor?: string;
  action?: string;
  kind?: string;
  name?: string;
  from?: string;
  to?: string;
}

export const auditQuery = (filter: AuditFilter) =>
  infiniteQueryOptions({
    queryKey: ["audit", filter],
    queryFn: ({ pageParam }) => api.get<Page<AuditEntry>>("/v1/audit", { ...filter, limit: 50, before: pageParam || undefined }),
    initialPageParam: 0,
    getNextPageParam: (page) => page.next ?? undefined,
  });
