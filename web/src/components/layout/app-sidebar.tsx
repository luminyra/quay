import { useQuery } from "@tanstack/react-query";
import { Link, useMatchRoute } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { nav } from "@/components/layout/nav";
import { NavUser } from "@/components/layout/nav-user";
import { Logo } from "@/components/logo";
import { Sidebar, SidebarContent, SidebarFooter, SidebarGroup, SidebarGroupLabel, SidebarHeader, SidebarMenu, SidebarMenuBadge, SidebarMenuButton, SidebarMenuItem, SidebarRail, useSidebar } from "@/components/ui/sidebar";
import { overviewQuery } from "@/lib/queries";

// Brand is quay's mark and name, linking home; compact drops the line
// under the name.
export function Brand({ compact }: { compact?: boolean }) {
  const { t } = useTranslation();
  return (
    <Link to="/" className="flex items-center gap-2.5 rounded-md outline-ring focus-visible:outline-2">
      <Logo className={compact ? "size-7 shrink-0" : "size-8 shrink-0"} />
      <span className="flex flex-col leading-none group-data-[collapsible=icon]:hidden">
        <span className="text-[17px] font-semibold tracking-tight">quay</span>
        {!compact && <span className="mt-1 text-xs text-muted-foreground">{t("nav.tagline")}</span>}
      </span>
    </Link>
  );
}

export function AppSidebar() {
  const { t } = useTranslation();
  const overview = useQuery(overviewQuery);
  const changes = overview.data?.draft.changes ?? 0;
  const { setOpenMobile } = useSidebar();
  const matchRoute = useMatchRoute();
  return (
    <Sidebar collapsible="icon">
      <SidebarHeader className="h-14 justify-center px-3">
        <Brand />
      </SidebarHeader>
      <SidebarContent>
        {nav.map((group, i) => (
          <SidebarGroup key={group.title ?? i}>
            {group.title && <SidebarGroupLabel>{t(`nav.groups.${group.title}`)}</SidebarGroupLabel>}
            <SidebarMenu>
              {group.items.map((item) => (
                <SidebarMenuItem key={item.to}>
                  <SidebarMenuButton
                    isActive={!!matchRoute({ to: item.to, fuzzy: item.to !== "/" })}
                    tooltip={t(`nav.pages.${item.label}`)}
                    className="relative text-muted-foreground hover:text-foreground data-active:font-semibold data-active:text-foreground data-active:before:absolute data-active:before:inset-y-2 data-active:before:left-0 data-active:before:w-[3px] data-active:before:rounded-full data-active:before:bg-flow data-active:[&_svg]:text-flow"
                    render={<Link to={item.to} onClick={() => setOpenMobile(false)} />}
                  >
                    <item.icon />
                    <span>{t(`nav.pages.${item.label}`)}</span>
                  </SidebarMenuButton>
                  {item.label === "draft" && changes > 0 && <SidebarMenuBadge className="rounded-full bg-lamp-wash text-warning tabular-nums">{changes}</SidebarMenuBadge>}
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarFooter>
        <NavUser />
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  );
}
