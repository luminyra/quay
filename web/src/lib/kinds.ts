import type { Kind } from "@/lib/api";

// newName stands in a page's path for a resource not created yet; no
// resource's name can start with "~".
export const newName = "~new";

// The page of each kind of resource, and the key of its strings.
export const kindPath = { route: "/routes", cluster: "/clusters", provider: "/providers" } as const satisfies Record<Kind, string>;
export const kindKey = { route: "routes", cluster: "clusters", provider: "providers" } as const satisfies Record<Kind, string>;
