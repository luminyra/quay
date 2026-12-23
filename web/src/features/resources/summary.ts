import type { Item } from "@/lib/api";
import { get, objs, str, strs } from "@/lib/spec";

import { providerKind } from "./provider-form";

// summary is a line about what a resource does, for its row and its ticket.
export function summary(r: Item): string {
  const s = r.spec;
  if (r.kind === "route") {
    const match = str(s, "match.prefix") ? `${str(s, "match.prefix")}*` : str(s, "match.path") || "/*";
    const hosts = strs(s, "match.hosts");
    const methods = strs(s, "match.methods");
    const to = str(s, "cluster") || objs(s, "split").map((x) => `${x.cluster}:${x.weight ?? ""}`).join(" ");
    return [methods.join(","), hosts.length ? `${hosts.join(",")}${match}` : match, "→", to].filter(Boolean).join(" ");
  }
  if (r.kind === "cluster") {
    const protocol = str(s, "protocol") || "http1";
    const discovery = get(s, "discovery");
    const where = discovery ? `${str(s, "discovery.discoverer")}:${str(s, "discovery.service")}` : objs(s, "endpoints").map((e) => String(e.address)).join(", ");
    return `${protocol} · ${where}`;
  }
  return providerKind(s) ?? "";
}
