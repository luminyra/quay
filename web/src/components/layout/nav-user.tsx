import { ChevronsUpDown, Languages, LogOut, Monitor, Moon, Sun } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { SidebarMenu, SidebarMenuButton, SidebarMenuItem, useSidebar } from "@/components/ui/sidebar";
import { useSession } from "@/context/session";
import { type Theme, useTheme } from "@/context/theme-provider";
import { type Language, languages } from "@/i18n";

// NavUser holds who is signed in, the language, the color scheme and
// signing out.
export function NavUser() {
  const { t, i18n } = useTranslation();
  const { me, config, signOut } = useSession();
  const { theme, setTheme } = useTheme();
  const { isMobile } = useSidebar();
  const host = new URL(config.server).host;
  const who = (
    <>
      <Avatar className="size-8 rounded-full">
        <AvatarFallback className="bg-sidebar-accent text-sidebar-accent-foreground uppercase">{me.name.replace(/^key:/, "").slice(0, 1)}</AvatarFallback>
      </Avatar>
      <span className="grid flex-1 text-left text-sm leading-tight">
        <span className="truncate font-medium">{me.name}</span>
        <span className="truncate text-xs text-muted-foreground">{t(`roles.${me.role}`)}</span>
      </span>
    </>
  );
  const schemes: [Theme, string, typeof Sun][] = [
    ["system", t("nav.system"), Monitor],
    ["light", t("nav.light"), Sun],
    ["dark", t("nav.dark"), Moon],
  ];
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger render={<SidebarMenuButton size="lg" className="data-popup-open:bg-sidebar-accent data-popup-open:text-sidebar-accent-foreground" />}>
            {who}
            <ChevronsUpDown className="ml-auto size-4" />
          </DropdownMenuTrigger>
          <DropdownMenuContent className="min-w-56" side={isMobile ? "top" : "right"} align="end" sideOffset={4}>
            <DropdownMenuGroup>
              <DropdownMenuLabel className="flex flex-col font-normal">
                <span className="truncate font-medium text-foreground">{me.name}</span>
                <span className="truncate text-xs">{t(me.via === "ward" ? "nav.viaWard" : "nav.viaKey", { role: t(`roles.${me.role}`) })}</span>
                <span className="truncate text-xs">{host}</span>
              </DropdownMenuLabel>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuLabel>{t("nav.language")}</DropdownMenuLabel>
              <DropdownMenuRadioGroup value={i18n.resolvedLanguage} onValueChange={(lng: Language) => i18n.changeLanguage(lng)}>
                {(Object.keys(languages) as Language[]).map((lng) => (
                  <DropdownMenuRadioItem key={lng} value={lng} closeOnClick={false}>
                    <Languages />
                    {languages[lng]}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuGroup>
              <DropdownMenuLabel>{t("nav.appearance")}</DropdownMenuLabel>
              <DropdownMenuRadioGroup value={theme} onValueChange={(v: Theme) => setTheme(v)}>
                {schemes.map(([value, label, Icon]) => (
                  <DropdownMenuRadioItem key={value} value={value} closeOnClick={false}>
                    <Icon />
                    {label}
                  </DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onClick={signOut}>
              <LogOut />
              {t("nav.signOut")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  );
}
