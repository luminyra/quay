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
