import { Outlet, useLocation } from "@tanstack/react-router";
import { motion } from "motion/react";

import { AppSidebar } from "@/components/layout/app-sidebar";
import { TopBar } from "@/components/layout/top-bar";
import { SidebarInset, SidebarProvider } from "@/components/ui/sidebar";

// The sidebar remembers whether it is open in a cookie, as shadcn's does.
function sidebarOpen(): boolean {
  return !document.cookie.split("; ").includes("sidebar_state=false");
}

// AuthenticatedLayout is the shell of a signed-in console: the sidebar,
// the top bar and the page, which fades in as the route changes.
export function AuthenticatedLayout() {
  const pathname = useLocation({ select: (l) => l.pathname });
  return (
    <SidebarProvider defaultOpen={sidebarOpen()}>
      <AppSidebar />
      <SidebarInset className="min-w-0">
        <TopBar />
        <motion.main key={pathname} initial={{ opacity: 0 }} animate={{ opacity: 1 }} transition={{ duration: 0.15 }} className="mx-auto w-full max-w-[76rem] px-4 pt-6 pb-16 sm:px-8 md:pt-8">
          <Outlet />
        </motion.main>
      </SidebarInset>
    </SidebarProvider>
  );
}
