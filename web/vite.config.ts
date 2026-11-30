import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  base: "/",
  plugins: [react(), tailwindcss()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes("node_modules/react-dom") || id.includes("node_modules/react/") || id.includes("node_modules/react-router")) {
            return "vendor-react";
          }
          if (id.includes("node_modules/@radix-ui")) {
            return "vendor-radix";
          }
          if (id.includes("node_modules/lucide-react")) {
            return "vendor-icons";
          }
          return undefined;
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      // Keep the browser-facing Host so the backend's Origin/CSRF check sees the same host
      // the browser reports for cookie-authenticated writes.
      "/api": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
      "/app": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
      // Same-origin bridge script loaded by the published shell (/app/{slug}).
      "/atoms-host.js": {
        target: "http://127.0.0.1:8080",
        changeOrigin: false,
      },
    },
  },
});
