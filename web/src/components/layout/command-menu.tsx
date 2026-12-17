import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { Boxes, KeyRound, Languages, LogOut, Monitor, Moon, Route as RouteIcon, Sun } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import { nav } from "@/components/layout/nav";
import { Command, CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList, CommandSeparator } from "@/components/ui/command";
import { useSession } from "@/context/session";
import { type Theme, useTheme } from "@/context/theme-provider";
import { type Language, languages } from "@/i18n";
import type { Kind } from "@/lib/api";
import { kindKey, kindPath } from "@/lib/kinds";
import { resourcesQuery } from "@/lib/queries";

const icons: Record<Kind, typeof Boxes> = { route: RouteIcon, cluster: Boxes, provider: KeyRound };

// CommandMenu jumps to any page or resource, and switches the language
// and the scheme, from the keyboard.
export default function CommandMenu({ open, onOpenChange }: { open: boolean; onOpenChange: (open: boolean) => void }) {
  const { t, i18n } = useTranslation();
  const { signOut } = useSession();
  const { setTheme } = useTheme();
  const navigate = useNavigate();
  const resources = useQuery({ ...resourcesQuery(), enabled: open });
  const run = (action: () => unknown) => {
    onOpenChange(false);
    void action();
  };
  const schemes: [Theme, string, ReactNode][] = [
    ["light", t("nav.light"), <Sun key="light" />],
    ["dark", t("nav.dark"), <Moon key="dark" />],
    ["system", t("nav.system"), <Monitor key="system" />],
  ];
  const live = (resources.data ?? []).filter((r) => r.change !== "removed");
  return (
    <CommandDialog open={open} onOpenChange={onOpenChange} title={t("finder.title")} description={t("finder.description")}>
      <Command>
        <CommandInput placeholder={t("finder.placeholder")} />
        <CommandList>
          <CommandEmpty>{t("finder.empty")}</CommandEmpty>
          <CommandGroup heading={t("finder.pages")}>
            {nav.flatMap((g) =>
              g.items.map((item) => (
                <CommandItem key={item.to} value={`page ${t(`nav.pages.${item.label}`)} ${item.label}`} onSelect={() => run(() => navigate({ to: item.to }))}>
                  <item.icon />
                  {t(`nav.pages.${item.label}`)}
                </CommandItem>
              )),
            )}
          </CommandGroup>
          {(["route", "cluster", "provider"] as Kind[]).map((kind) => {
            const items = live.filter((r) => r.kind === kind);
            if (items.length === 0) return null;
            const Icon = icons[kind];
            return (
              <CommandGroup key={kind} heading={t(`nav.pages.${kindKey[kind]}`)}>
                {items.map((r) => (
                  <CommandItem key={r.name} value={`${kind} ${r.name}`} onSelect={() => run(() => navigate({ to: `${kindPath[kind]}/$name`, params: { name: r.name } }))}>
                    <Icon />
                    <span className="font-mono text-[13px]">{r.name}</span>
                  </CommandItem>
                ))}
              </CommandGroup>
            );
          })}
          <CommandSeparator />
          <CommandGroup heading={t("finder.preferences")}>
            {schemes.map(([value, label, icon]) => (
              <CommandItem key={value} value={`scheme ${label}`} onSelect={() => run(() => setTheme(value))}>
                {icon}
                {t("finder.scheme", { name: label })}
              </CommandItem>
            ))}
            {(Object.keys(languages) as Language[])
              .filter((lng) => lng !== i18n.resolvedLanguage)
              .map((lng) => (
                <CommandItem key={lng} value={`language ${languages[lng]}`} onSelect={() => run(() => i18n.changeLanguage(lng))}>
                  <Languages />
                  {t("finder.language", { name: languages[lng] })}
                </CommandItem>
              ))}
            <CommandItem value={`sign out ${t("nav.signOut")}`} onSelect={() => run(signOut)}>
              <LogOut />
              {t("nav.signOut")}
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
