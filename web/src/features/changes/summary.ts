import { useTranslation } from "react-i18next";

import type { Change, Changed, Kind } from "@/lib/api";

const kinds: Kind[] = ["route", "cluster", "provider"];
const order: Change[] = ["modified", "added", "removed"];

// useSummary says what a set of changes does in a line, as the message of a
// revision would.
export function useSummary(): (changes: Changed[]) => string {
  const { t } = useTranslation();
  return (changes) =>
    kinds
      .flatMap((kind) =>
        order.flatMap((change) => {
          const names = changes.filter((c) => c.kind === kind && c.change === change).map((c) => c.name);
          if (names.length === 0) return [];
          const few = names.slice(0, 3).join(t("draft.summary.names"));
          const rest = names.length - 3;
          return [t(`draft.summary.${change}`, { kind: t(`draft.summary.${kind}`), names: rest > 0 ? t("draft.summary.more", { names: few, count: rest }) : few })];
        }),
      )
      .join(t("draft.summary.join"));
}
