import { readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { build, defineConfig, type Plugin } from "vite";

// The public landing page (web/site). Same brand components as the dashboard,
// built on its own into dist-site/ for static hosting at https://herald.tdvorak.dev
// (Runway). The 404 page needs absolute asset URLs because a host serves it
// at any depth. SITE_BASE overrides the base for a host under a subpath.
const here = import.meta.dirname;
const out = path.resolve(here, "dist-site");
const ssrOut = path.resolve(here, "dist-site-ssr");

/**
 * After the browser build, render the page once on the server and write the
 * HTML into dist-site/index.html, so the first paint and crawlers need no
 * JavaScript. The browser then hydrates it. The Inter face the headline uses
 * is preloaded, since it is the largest thing on the first screen.
 */
function prerender(): Plugin {
  return {
    name: "herald-prerender",
    apply: (_, env) => env.command === "build" && !env.isSsrBuild,
    async closeBundle() {
      await build({
        configFile: path.resolve(here, "vite.site.config.ts"),
        logLevel: "warn",
        build: { ssr: path.resolve(here, "site/entry-server.tsx"), outDir: ssrOut, emptyOutDir: true },
      });
      // SAFETY: the bundle was built from site/entry-server.tsx just above, which exports render(): string.
      const mod = (await import(pathToFileURL(path.join(ssrOut, "entry-server.js")).href)) as { render: () => string };
      const page = path.join(out, "index.html");
      const base = process.env["SITE_BASE"] ?? "/";
      const assets = readdirSync(path.join(out, "assets"));
      // Preload the faces used above the fold: Inter for the headline and lede,
      // IBM Plex Mono for the console endpoint, event names and plate labels.
      const inter = assets.find((f) => /^inter-latin-wght-normal-.*\.woff2$/.test(f));
      const mono = assets.find((f) => /^ibm-plex-mono-latin-400-normal-.*\.woff2$/.test(f));
      const preload = [
        inter ? `<link rel="preload" href="${base}assets/${inter}" as="font" type="font/woff2" crossorigin />` : "",
        mono ? `<link rel="preload" href="${base}assets/${mono}" as="font" type="font/woff2" crossorigin />` : "",
      ]
        .filter(Boolean)
        .join("\n  ");
      const html = readFileSync(page, "utf8")
        .replace('<div id="root"></div>', `<div id="root">${mod.render()}</div>`)
        .replace("</head>", `${preload ? `${preload}\n  ` : ""}</head>`);
      writeFileSync(page, html);
      rmSync(ssrOut, { recursive: true, force: true });
    },
  };
}

export default defineConfig(({ isSsrBuild }) => ({
  root: path.resolve(here, "site"),
  base: process.env["SITE_BASE"] ?? "/",
  plugins: [react(), tailwindcss(), prerender()],
  resolve: { alias: { "@": path.resolve(here, "src") } },
  // Screenshots live in docs/web/screens, shared with the README.
  server: { fs: { allow: [path.resolve(here, "..")] } },
  build: isSsrBuild
    ? {}
    : {
        outDir: out,
        emptyOutDir: true,
        rolldownOptions: {
          input: {
            index: path.resolve(here, "site/index.html"),
            "404": path.resolve(here, "site/404.html"),
          },
        },
      },
}));
