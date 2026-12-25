import type { Product } from "@luminyra/console/console";
import { MutationCache, QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { productArt } from "@/product-art";

declare module "@tanstack/react-query" {
  interface Register {
    // inline marks a mutation whose error its form or dialog shows.
    mutationMeta: { inline?: boolean };
  }
}

// What this console has of its own, whether it stands alone (main.tsx) or in
// another page (embed.tsx).

export const product: Product = { name: "quay", ...productArt };

// The queries a change never touches: the configuration, who signed in,
// and the sign-in itself.
const keep = new Set(["config", "login", "me", "oidc-callback"]);

// Any successful change refreshes every list on screen; a change that
// fails says why in a toast, unless its form shows the error itself. The API
// client hears of a session that ended (lib/api.ts).
export function queryClient(): QueryClient {
  const client: QueryClient = new QueryClient({
    defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
    mutationCache: new MutationCache({
      onSuccess: () => client.invalidateQueries({ predicate: (q) => !keep.has(String(q.queryKey[0])) }),
      onError: (error, _variables, _context, mutation) => {
        if (!mutation.meta?.inline) toast.error(error.message);
      },
    }),
  });
  return client;
}
