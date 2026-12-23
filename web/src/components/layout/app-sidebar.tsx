import { useQuery } from "@tanstack/react-query";
import { Link, useLocation } from "@tanstack/react-router";
import { motion } from "motion/react";
import { useTranslation } from "react-i18next";

import { nav, within } from "@/components/layout/nav";
import { Logo } from "@/components/logo";
import { Sidebar, SidebarContent, SidebarGroup, SidebarGroupLabel, SidebarHeader, SidebarMenu, SidebarMenuButton, SidebarMenuItem, SidebarRail, useSidebar } from "@/components/ui/sidebar";
import { overviewQuery } from "@/lib/queries";

// Brand is quay's mark and name, linking home; compact drops the line
// under the name.
export function Brand({ compact }: { compact?: boolean }) {
  const { t } = useTranslation();
  return (
    <Link to="/" aria-label="quay" className="flex items-center gap-2.5 rounded-md outline-sidebar-ring focus-visible:outline-2">
      <Logo className={compact ? "size-7 shrink-0" : "size-8 shrink-0"} />
      <span className="flex flex-col leading-none group-data-[collapsible=icon]:hidden">
        <span className="text-xl font-semibold tracking-tight">quay</span>
        {!compact && <span className="mt-1 text-xs text-sidebar-muted">{t("nav.tagline")}</span>}
      </span>
    </Link>
  );
}

export function AppSidebar() {
  const { t } = useTranslation();
  const overview = useQuery(overviewQuery);
  const changes = overview.data?.draft.changes ?? 0;
  const { setOpenMobile } = useSidebar();
  const pathname = useLocation({ select: (l) => l.pathname });
  return (
    <Sidebar collapsible="icon" role="navigation">
      <SidebarHeader className="h-[4.5rem] justify-center px-7 group-data-[collapsible=icon]:items-center group-data-[collapsible=icon]:px-0">
        <Brand />
      </SidebarHeader>
      <SidebarContent>
        {nav.map((group, i) => (
          <SidebarGroup key={group.title ?? i} className="px-4 py-1 group-data-[collapsible=icon]:px-0">
            {group.title && <SidebarGroupLabel className="mb-1 text-xs font-medium text-sidebar-muted">{t(`nav.groups.${group.title}`)}</SidebarGroupLabel>}
            <SidebarMenu className="gap-0.5 group-data-[collapsible=icon]:items-center">
              {group.items.map((item) => {
                const active = within(pathname, item.to);
                const waiting = item.label === "draft" && changes > 0;
                return (
                  <SidebarMenuItem key={item.to}>
                    {/* The selected page's tab slides to it from the last one. It sits
                        behind the button, which clips what overflows it. */}
                    {active && <motion.span layoutId="nav-active" className="absolute inset-0 rounded-lg ticket [--notch:5px] [--stub:calc(100%-2.25rem)] bg-[light-dark(#ffffff,#e8edf9)] group-data-[collapsible=icon]:mask-none group-data-[collapsible=icon]:inset-x-auto group-data-[collapsible=icon]:left-1/2 group-data-[collapsible=icon]:size-10 group-data-[collapsible=icon]:-translate-x-1/2" transition={{ type: "spring", bounce: 0.18, duration: 0.45 }} aria-hidden="true" />}
                    <SidebarMenuButton
                      isActive={active}
                      tooltip={t(`nav.pages.${item.label}`)}
                      className="h-9 gap-3 rounded-lg px-3 font-medium text-sidebar-muted ring-sidebar-ring group-data-[collapsible=icon]:size-10! group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:p-0! relative z-1 transition-colors duration-200 hover:bg-white/10 hover:text-sidebar-foreground data-active:bg-transparent data-active:font-medium data-active:text-on-tint data-active:hover:bg-transparent data-active:hover:text-on-tint [&_svg]:size-[1.125rem]! [&_svg]:transition-transform [&_svg]:duration-300 [&_svg]:ease-spring [&_svg]:text-current"
                      render={<Link to={item.to} aria-label={t(`nav.pages.${item.label}`)} onClick={() => setOpenMobile(false)} />}
                    >
                      <item.icon />
                      <span className="group-data-[collapsible=icon]:hidden">{t(`nav.pages.${item.label}`)}</span>
                      {waiting && (
                        <span className="ml-auto rounded-full bg-waiting-wash px-2 py-0.5 text-xs font-medium text-warning tabular-nums group-data-[collapsible=icon]:hidden" aria-label={t("overview.draftChanges", { count: changes })}>
                          {changes}
                        </span>
                      )}
                    </SidebarMenuButton>
                  </SidebarMenuItem>
                );
              })}
            </SidebarMenu>
          </SidebarGroup>
        ))}
      </SidebarContent>
      <SidebarRail />
    </Sidebar>
  );
}
