import { Crumbs } from "@luminyra/console/crumbs";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";
import { newName } from "@/lib/kinds";

// PageCrumbs leads back from an item's page to its list; a list is named by
// its title alone.
export function PageCrumbs() {
  const { t } = useTranslation();
  const pathname = useLocation({ select: (l) => l.pathname });
  const item = nav.flatMap((g) => g.items).find((i) => within(pathname, i.to));
  if (!item || pathname.length <= item.to.length + 1) return null;
  const raw = decodeURIComponent(pathname.slice(item.to.length + 1));
  const list = { label: t(`nav.pages.${item.label}`), to: item.to };
  return <Crumbs items={[list, { label: raw === newName ? t("common.new") : item.label === "revisions" ? `#${raw}` : raw }]} back={list} />;
}
