import { CommandPalette, PaletteGroup, PaletteRow } from "@luminyra/console/command-palette";
import type { CommandMenuProps } from "@luminyra/console/shell";
import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Plus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { nav } from "@/components/layout/nav";
import { useSession } from "@/context/session";
import type { Kind } from "@/lib/api";
import { kindIcon, kindKey, kindPath, newName } from "@/lib/kinds";
import { resourcesQuery } from "@/lib/queries";

const order: Kind[] = ["route", "cluster", "provider"];

// CommandMenu jumps to any page or resource, starts a new resource, and
// changes the console's preferences, from the keyboard.
export default function CommandMenu({ open, onOpenChange }: CommandMenuProps) {
  const { t } = useTranslation();
  const { can, signOut } = useSession();
  const navigate = useNavigate();
  const resources = useQuery({ ...resourcesQuery(), enabled: open });
  const live = (resources.data ?? []).filter((r) => r.change !== "removed");
  const [query, setQuery] = useState("");
  return (
    <CommandPalette open={open} onOpenChange={onOpenChange} query={query} onQueryChange={setQuery} onSignOut={signOut}>
      <PaletteGroup heading={t("finder.pages")}>
        {nav.flatMap((g) => g.items.map((item) => (
          <PaletteRow key={item.to} value={`page ${item.to}`} keywords={[t(`nav.pages.${item.label}`), item.label]} icon={item.icon} title={t(`nav.pages.${item.label}`)} opens={{ path: item.to }} />
        )))}
      </PaletteGroup>

      {order.map((kind) => {
        const items = live.filter((r) => r.kind === kind);
        const key = kindKey[kind];
        if (items.length === 0 && !can("editor")) return null;
        return (
          <PaletteGroup key={kind} heading={t(`nav.pages.${key}`)}>
            {items.map((r) => {
              const path = `${kindPath[kind]}/${encodeURIComponent(r.name)}`;
              return <PaletteRow key={r.name} value={`${kind} ${r.name}`} keywords={[r.name, t(`kinds.${kind}`)]} icon={kindIcon[kind]} title={r.name} sub={t(`kinds.${kind}`)} opens={{ title: r.name, sub: t(`kinds.${kind}`), path }} />;
            })}
            {can("editor") && <PaletteRow value={`action new ${kind}`} keywords={[t(`${key}.new`), "new", kind]} icon={Plus} title={t(`${key}.new`)} runs={() => navigate({ to: `${kindPath[kind]}/$name`, params: { name: newName } })} />}
          </PaletteGroup>
        );
      })}
    </CommandPalette>
  );
}
