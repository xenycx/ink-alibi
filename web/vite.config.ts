import { defineConfig } from "vite";
import { resolve } from "node:path";

// Port of the Go server the dev proxy talks to (API_PORT=8081 npm run dev to point elsewhere).
const api = `localhost:${process.env.API_PORT ?? "8080"}`;

export default defineConfig({
  build: {
    outDir: "../server/webdist/dist",
    emptyOutDir: true,
    target: "es2022",
    assetsInlineLimit: 0,
    rollupOptions: {
      input: {
        main: resolve(import.meta.dirname, "index.html"),
        admin: resolve(import.meta.dirname, "admin.html"),
        setup: resolve(import.meta.dirname, "setup.html"),
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/ws": { target: `ws://${api}`, ws: true },
      "/admin/api": { target: `http://${api}` },
      "/healthz": { target: `http://${api}` },
      "/api": { target: `http://${api}` },
      "/sounds": { target: `http://${api}` },
    },
  },
});
