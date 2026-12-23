import path from "node:path";

import { lookFirst } from "@luminyra/console/vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import { defineConfig } from "vite";

// The console is a static site in dist/, deployed apart from the control
// plane. `pnpm dev` proxies the API to the control plane at QUAY_CONTROL,
// so the console calls its own origin as it does behind a reverse proxy;
// a public/config.json naming a server calls that server instead.
const server = process.env.QUAY_CONTROL ?? "http://127.0.0.1:9902";

export default defineConfig({
  base: "./",
  plugins: [react(), tailwindcss(), lookFirst()],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "src") },
  },
  // The dev server serves @luminyra/console as source, one copy of it, and
  // bundles what that imports, which it does not look for in a package.
  optimizeDeps: {
    exclude: ["@luminyra/console"],
    include: ["@base-ui/react/*", "@tanstack/react-table", "class-variance-authority", "cmdk", "i18next-browser-languagedetector", "motion/react", "react-dom/client"],
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    assetsDir: "assets",
  },
  server: {
    proxy: {
      "/v1": server,
    },
  },
});
