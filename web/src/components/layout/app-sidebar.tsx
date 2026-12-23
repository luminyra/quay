import { Sidebar } from "@luminyra/console/sidebar";
import { useQuery } from "@tanstack/react-query";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";
import { overviewQuery } from "@/lib/queries";

export function AppSidebar() {
  const { t } = useTranslation();
  const changes = useQuery(overviewQuery).data?.draft.changes ?? 0;
  const pathname = useLocation({ select: (l) => l.pathname });
  const groups = nav.map((group) => ({
    title: group.title && t(`nav.groups.${group.title}`),
    items: group.items.map((item) => ({
      to: item.to,
      label: t(`nav.pages.${item.label}`),
      icon: item.icon,
      active: within(pathname, item.to),
      ...(item.label === "draft" && { count: changes, countLabel: t("overview.draftChanges", { count: changes }) }),
    })),
  }));
  return <Sidebar tagline={t("nav.tagline")} groups={groups} />;
}
