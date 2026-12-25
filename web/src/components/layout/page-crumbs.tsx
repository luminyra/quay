import { Crumbs } from "@luminyra/console/crumbs";
import { useLocation } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";
import { newName } from "@/lib/kinds";

// PageCrumbs names the page's group, the page and, on an item's page, the
// item. A page outside any group is named by its title alone.
export function PageCrumbs() {
  const { t } = useTranslation();
  const pathname = useLocation({ select: (l) => l.pathname });
  const group = nav.find((g) => g.items.some((i) => within(pathname, i.to)));
  const item = group?.items.find((i) => within(pathname, i.to));
  if (!group?.title || !item) return null;
  const outer = { label: t(`nav.groups.${group.title}`), wide: true };
  const raw = decodeURIComponent(pathname.slice(item.to.length + 1));
  const list = { label: t(`nav.pages.${item.label}`), to: item.to };
  if (pathname.length <= item.to.length + 1) return <Crumbs items={[outer, list]} />;
  return <Crumbs items={[outer, list, { label: raw === newName ? t("common.new") : item.label === "revisions" ? `#${raw}` : raw }]} back={list} />;
}
