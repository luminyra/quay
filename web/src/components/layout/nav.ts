import { Boxes, FileDiff, History, KeyRound, LayoutDashboard, type LucideIcon, Radio, Route, ScrollText } from "lucide-react";

import type { LinkProps } from "@tanstack/react-router";

export interface NavItem {
  to: NonNullable<LinkProps["to"]>;
  label: "overview" | "routes" | "clusters" | "providers" | "draft" | "revisions" | "gateways" | "audit";
  icon: LucideIcon;
}

export interface NavGroup {
  title?: "configuration" | "publishing" | "operations";
  items: NavItem[];
}

// nav lists the console's pages; every role sees them all, and what a
// role cannot do is left off the pages themselves.
export const nav: NavGroup[] = [
  { items: [{ to: "/", label: "overview", icon: LayoutDashboard }] },
  {
    title: "configuration",
    items: [
      { to: "/routes", label: "routes", icon: Route },
      { to: "/clusters", label: "clusters", icon: Boxes },
      { to: "/providers", label: "providers", icon: KeyRound },
    ],
  },
  {
    title: "publishing",
    items: [
      { to: "/draft", label: "draft", icon: FileDiff },
      { to: "/revisions", label: "revisions", icon: History },
    ],
  },
  {
    title: "operations",
    items: [
      { to: "/gateways", label: "gateways", icon: Radio },
      { to: "/audit", label: "audit", icon: ScrollText },
    ],
  },
];

// within says whether the page at pathname is the one at path, or under it.
export function within(pathname: string, path: string): boolean {
  return pathname === path || (path !== "/" && pathname.startsWith(`${path}/`));
}
