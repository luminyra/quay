import "@/zod";
import { CSPProvider } from "@base-ui/react/csp-provider";
import { MutationCache, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { toast } from "sonner";

import { App } from "@/app";
import { MotionProvider } from "@/components/motion";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ThemeProvider } from "@/context/theme-provider";
import { ready } from "@/i18n";
import "sonner/dist/styles.css";
import "@/styles.css";

declare module "@tanstack/react-query" {
  interface Register {
    // inline marks a mutation whose error its form or dialog shows.
    mutationMeta: { inline?: boolean };
  }
}

// The queries a change never touches: the configuration, who signed in,
// and the sign-in itself.
const keep = new Set(["config", "login", "me", "oidc-callback"]);

// Any successful change refreshes every list on screen; a change that
// fails says why in a toast, unless its form shows the error itself.
const queryClient: QueryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: 10_000, retry: 1 } },
  mutationCache: new MutationCache({
    onSuccess: () => queryClient.invalidateQueries({ predicate: (q) => !keep.has(String(q.queryKey[0])) }),
    onError: (error, _variables, _context, mutation) => {
      if (!mutation.meta?.inline) toast.error(error.message);
    },
  }),
});

// The console runs under a CSP without inline <style> or eval: Base UI
// injects no style (styles.css holds the one rule it would), and neither
// does sonner; zod validates without compiling code.
// The active language is loaded before the first render, so no raw keys
// show while its chunk arrives.
await ready;
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <CSPProvider disableStyleElements>
      <QueryClientProvider client={queryClient}>
        <ThemeProvider>
          <MotionProvider>
            <TooltipProvider delay={300}>
              <App />
              <Toaster position="bottom-right" />
            </TooltipProvider>
          </MotionProvider>
        </ThemeProvider>
      </QueryClientProvider>
    </CSPProvider>
  </StrictMode>,
);
