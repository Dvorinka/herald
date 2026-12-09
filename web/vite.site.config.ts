import path from "node:path";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The public landing page (web/site). Same brand components as the dashboard,
// built on its own into dist-site/ for static hosting at https://herald.tdvorak.dev
// (Runway). The 404 page needs absolute asset URLs because a host serves it
// at any depth. SITE_BASE overrides the base for a host under a subpath.
export default defineConfig({
  root: path.resolve(import.meta.dirname, "site"),
  base: process.env["SITE_BASE"] ?? "/",
  plugins: [react(), tailwindcss()],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  // Screenshots live in docs/web/screens, shared with the README.
  server: { fs: { allow: [path.resolve(import.meta.dirname, "..")] } },
  build: {
    outDir: path.resolve(import.meta.dirname, "dist-site"),
    emptyOutDir: true,
    rolldownOptions: {
      input: {
        index: path.resolve(import.meta.dirname, "site/index.html"),
        "404": path.resolve(import.meta.dirname, "site/404.html"),
      },
    },
  },
});
