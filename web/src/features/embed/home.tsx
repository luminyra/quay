import { HomeBody } from "@luminyra/console/embed";
import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";

import { Waiting, waiting } from "@/features/overview/waiting";
import { overviewQuery } from "@/lib/queries";

// Home is quay on the first page of a unified console: the live revision, what
// is not published, how many gateways have it, and what waits for somebody.
export function Home() {
  const { t } = useTranslation();
  const { data: o, error } = useQuery({ ...overviewQuery, refetchInterval: 60_000 });
  const states = o?.nodes.states;
  return (
    <HomeBody
      loading={!o}
      error={o ? null : error}
      figures={[
        { label: t("overview.active"), value: o?.active ? `#${o.active.number}` : "—" },
        { label: t("overview.unpublished"), value: o?.draft.changes },
        { label: t("overview.onActive"), value: o?.nodes.total ? `${o.nodes.states.current}/${o.nodes.total}` : "—", tone: states?.failing ? "bad" : states?.behind || states?.offline ? "warn" : undefined },
      ]}
      count={waiting(o)}
      done={t(o && !o.nodes.total ? "overview.noGateways" : "overview.todoNone")}
    >
      <Waiting overview={o} />
    </HomeBody>
  );
}
