import { EntityIcon } from "@luminyra/console/entity-icon";
import { Link } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { ChangeBadge } from "@/components/badges";
import { summary } from "@/features/resources/summary";
import type { Changed } from "@/lib/api";
import type { Named } from "@/lib/changes";
import { kindPath } from "@/lib/kinds";

import { FieldChanges } from "./field-changes";

const icon = { route: "route", cluster: "cluster", provider: "credential" } as const;

// ChangeList is each changed resource with what changed in it. action is what
// may be done about one, at its right.
export function ChangeList({ was, is, changes, linked = true, action }: { was: Named[]; is: Named[]; changes: Changed[]; linked?: boolean; action?: (c: Changed) => ReactNode }) {
  const { t } = useTranslation();
  return (
    <ul className="divide-y">
      {changes.map((c) => {
        const find = (rs: Named[]) => rs.find((r) => r.kind === c.kind && r.name === c.name);
        const [before, after] = [find(was), find(is)];
        const one = after ?? before;
        return (
          <li key={`${c.kind}/${c.name}`} className="flex items-start gap-3 px-4 py-3 sm:px-5">
            <EntityIcon kind={icon[c.kind]} />
            <div className="flex min-w-0 flex-1 flex-col gap-2">
              <div className="flex min-h-7 flex-wrap items-center gap-x-2.5 gap-y-1 text-sm">
                <span className="text-muted-foreground">{t(`kinds.${c.kind}`)}</span>
                {c.change === "removed" || !linked ? (
                  <span className={c.change === "removed" ? "font-medium break-all text-muted-foreground line-through" : "font-medium break-all"}>{c.name}</span>
                ) : (
                  <Link to={`${kindPath[c.kind]}/$name`} params={{ name: c.name }} className="font-medium break-all text-link">
                    {c.name}
                  </Link>
                )}
                <ChangeBadge change={c.change} />
              </div>
              {c.change === "modified" && before && after ? <FieldChanges before={before.spec} after={after.spec} /> : one && <code className="font-mono text-[12.5px] [overflow-wrap:anywhere] text-muted-foreground">{summary({ ...one, version: 0 })}</code>}
            </div>
            {action?.(c)}
          </li>
        );
      })}
    </ul>
  );
}
