import type { FlowNode } from "@luminyra/console/flow-graph";
import { Link } from "@tanstack/react-router";
import { ArrowRight, Plus, TriangleAlert } from "lucide-react";
import { type ReactNode, useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";

import { useSession } from "@/context/session";
import type { Item } from "@/lib/api";
import { newName } from "@/lib/kinds";
import { readAddress, resolve } from "@/lib/match";
import { strs } from "@/lib/spec";
import { targets } from "@/lib/topology";

const link = "rounded-sm font-medium text-brand-ink underline-offset-4 outline-ring hover:underline focus-visible:outline-2 focus-visible:outline-offset-2";

// useAddress reads an address in a flow graph's search: which route the
// gateway would pick for it, and the way to one where none does. at says which
// nodes stand for a route.
export function useAddress(items: Item[], at: (route: Item) => string[]): (query: string) => { test: (n: FlowNode) => boolean; note: ReactNode } | undefined {
  const { t } = useTranslation();
  const { can } = useSession();
  const routes = useMemo(() => items.filter((i) => i.kind === "route"), [items]);
  return useCallback(
    (query: string) => {
      const asked = readAddress(query);
      if (!asked) return undefined;
      const { route, methods, conditional } = resolve(asked, routes);
      const address = `${asked.method} ${asked.host}${asked.path}`;
      // An address says no method: others that go elsewhere are told.
      const others = new Map<string, string[]>();
      if (!/^[a-z]+\s/i.test(query.trim())) {
        for (const method of new Set(routes.flatMap((r) => strs(r.spec, "match.methods")))) {
          const name = resolve({ ...asked, method }, routes).route?.name;
          if (name && name !== route?.name) others.set(name, [...(others.get(name) ?? []), method]);
        }
      }
      const ids = new Set(route ? at(route) : []);
      return {
        test: (n: FlowNode) => ids.has(n.id),
        note: (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
            {route ? (
              <>
                <code className="font-mono text-[13px] break-all">{address}</code>
                <ArrowRight className="size-4 text-muted-foreground" aria-hidden="true" />
                <Link to="/routes/$name" params={{ name: route.name }} className={link}>
                  {route.name}
                </Link>
                <ArrowRight className="size-4 text-muted-foreground" aria-hidden="true" />
                <span>{targets(route.spec).map((x) => (x.percent === undefined ? x.cluster : `${x.cluster} ${x.percent}%`)).join(", ")}</span>
              </>
            ) : (
              <>
                <TriangleAlert className="size-4 text-warning" aria-hidden="true" />
                {methods.length > 0 ? t("graph.otherMethods", { address, methods: methods.join(", ") }) : t("graph.noRoute", { address })}
                {can("editor") && methods.length === 0 && (
                  <Link to="/routes/$name" params={{ name: newName }} search={{ host: asked.host, path: asked.path }} className={`${link} inline-flex items-center gap-1`}>
                    <Plus className="size-4" aria-hidden="true" />
                    {t("graph.newAt")}
                  </Link>
                )}
              </>
            )}
            {[...others].map(([name, ms]) => (
              <span key={name} className="text-muted-foreground">
                {t("graph.other", { methods: ms.join(", "), name })}
              </span>
            ))}
            {conditional.length > 0 && <span className="text-muted-foreground">{t("graph.conditional", { names: conditional.map((r) => r.name).join(", ") })}</span>}
          </span>
        ),
      };
    },
    [routes, at, can, t],
  );
}
