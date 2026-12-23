import { Badge } from "@luminyra/console/ui/badge";
import { useTranslation } from "react-i18next";

import type { Change, NodeState } from "@/lib/api";

const changeVariant = { added: "success", modified: "warning", removed: "destructive" } as const;

// ChangeBadge says how the draft changes a resource against the active
// revision.
export function ChangeBadge({ change }: { change?: Change }) {
  const { t } = useTranslation();
  if (!change) return null;
  return <Badge variant={changeVariant[change]}>{t(`changes.${change}`)}</Badge>;
}

const stateVariant = { current: "success", behind: "warning", failing: "destructive", offline: "secondary" } as const;

// StateBadge says how a gateway stands with the active revision.
export function StateBadge({ state }: { state: NodeState }) {
  const { t } = useTranslation();
  return <Badge variant={stateVariant[state]}>{t(`gateways.states.${state}`)}</Badge>;
}
