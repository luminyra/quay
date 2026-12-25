import { moreLink, Todo } from "@luminyra/console/overview";
import { Link } from "@tanstack/react-router";
import { FileDiff, Server, Unplug } from "lucide-react";
import { useTranslation } from "react-i18next";

import type { GatewayNode, NodeState, Overview } from "@/lib/api";

const late = ["failing", "behind", "offline"] as const satisfies NodeState[];

// lateStates are the states of gateways that need a look, the worst first.
export const lateStates = (o?: Overview) => late.filter((s) => o?.nodes.states[s]);

// waiting counts the rows of Waiting.
export const waiting = (o?: Overview) => lateStates(o).length + Number(!!o?.consul?.error) + Number(!!o?.draft.changes);

// Waiting is what needs doing, as Todos: gateways without the active revision,
// a Consul mirror that failed and a draft with changes. nodes, where they were
// read, name a few of the gateways.
export function Waiting({ overview: o, nodes = [] }: { overview?: Overview; nodes?: GatewayNode[] }) {
  const { t } = useTranslation();
  const changes = o?.draft.changes ?? 0;
  return (
    <>
      {lateStates(o).map((s) => {
        const names = nodes.filter((n) => n.state === s).map((n) => n.name);
        return (
          <Todo key={s} icon={s === "offline" ? <Unplug /> : <Server />} tone={s === "failing" ? "bad" : "warn"} title={t(`overview.late.${s}`, { count: o!.nodes.states[s] })} action={<Link to="/gateways" className={moreLink}>{t("overview.allGateways")}</Link>}>
            {names.length > 0 && names.length < 4 && <span className="font-medium">{t("overview.lateNames", { names: names.join(t("draft.summary.names")) })}</span>}{t(`overview.lateHint.${s}`)}
          </Todo>
        );
      })}
      {o?.consul?.error && <Todo tone="bad" title={t("overview.consulFailed")}>{o.consul.error}</Todo>}
      {changes > 0 && (
        <Todo icon={<FileDiff />} title={t("overview.draftChanges", { count: changes })} action={<Link to="/draft" className={moreLink}>{t("overview.review")}</Link>}>
          {t("overview.draftWaiting")}
        </Todo>
      )}
    </>
  );
}
