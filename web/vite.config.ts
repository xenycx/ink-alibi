import { defineConfig } from "vite";
import { resolve } from "node:path";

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
      "/ws": { target: "ws://localhost:8080", ws: true },
      "/admin/api": { target: "http://localhost:8080" },
      "/healthz": { target: "http://localhost:8080" },
      "/api": { target: "http://localhost:8080" },
      "/sounds": { target: "http://localhost:8080" },
    },
  },
});
