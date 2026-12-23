import { Badge } from "@luminyra/console/ui/badge";
import { Minus, Pencil, Plus } from "lucide-react";
import { useTranslation } from "react-i18next";
import { cn } from "cn";

import type { Change, NodeState } from "@/lib/api";

const changeVariant = { added: "success", modified: "warning", removed: "destructive" } as const;

// ChangeBadge says how the draft changes a resource against the active
// revision.
export function ChangeBadge({ change }: { change?: Change }) {
  const { t } = useTranslation();
  if (!change) return null;
  return <Badge variant={changeVariant[change]}>{t(`changes.${change}`)}</Badge>;
}

const changeIcon = { added: Plus, modified: Pencil, removed: Minus };
const changeColor = { added: "bg-success/12 text-success", modified: "bg-warning/12 text-warning", removed: "bg-destructive/10 text-destructive" };

// ChangeMark is ChangeBadge where there is room for an icon alone.
export function ChangeMark({ change }: { change: Change }) {
  const { t } = useTranslation();
  const Icon = changeIcon[change];
  return (
    <span title={t(`changes.${change}`)} className={cn("grid size-4.5 place-items-center rounded [&_svg]:size-3!", changeColor[change])}>
      <Icon aria-hidden="true" />
      <span className="sr-only">{t(`changes.${change}`)}</span>
    </span>
  );
}

const stateVariant = { current: "success", behind: "warning", failing: "destructive", offline: "secondary" } as const;

// StateBadge says how a gateway stands with the active revision.
export function StateBadge({ state }: { state: NodeState }) {
  const { t } = useTranslation();
  return <Badge variant={stateVariant[state]}>{t(`gateways.states.${state}`)}</Badge>;
}
