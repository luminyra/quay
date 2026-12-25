import { Boxes, KeyRound, type LucideIcon, Route } from "lucide-react";

import type { Kind } from "@/lib/api";

// newName stands in a page's path for a resource not created yet; no
// resource's name can start with "~".
export const newName = "~new";

// The page of each kind of resource, and the key of its strings.
export const kindPath = { route: "/routes", cluster: "/clusters", provider: "/providers" } as const satisfies Record<Kind, string>;
export const kindKey = { route: "routes", cluster: "clusters", provider: "providers" } as const satisfies Record<Kind, string>;

// kindIcon stands for a kind in the menu, the search and at the head of its page.
export const kindIcon: Record<Kind, LucideIcon> = { route: Route, cluster: Boxes, provider: KeyRound };

// auditKinds are the kinds the audit log knows. Client policies have no pages
// here yet.
export const auditKinds = ["route", "cluster", "provider", "client_policy"] as const;
