/// <reference types="vitest/config" />
import path from "node:path";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

import { heraldMock } from "./mock/plugin.ts";

// Dev: /v1 is answered by the mock (web/mock), or proxied to a running herald
// server when HERALD_API_URL is set. The production build never contains the mock.
const target = process.env["HERALD_API_URL"];

export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    ...(target ? [] : [heraldMock({ preview: process.env["HERALD_MOCK"] === "1" })]),
  ],
  resolve: { alias: { "@": path.resolve(import.meta.dirname, "src") } },
  server: target ? { proxy: { "/v1": { target, changeOrigin: true } } } : {},
  build: {
    // Embedded production builds omit .map files (binary size); opt in
    // with HERALD_SOURCEMAPS=1 when debugging a deployed dashboard.
    sourcemap: process.env["HERALD_SOURCEMAPS"] === "1",
    // Vendors change less often than the app; separate chunks stay cached across deploys.
    rolldownOptions: {
      output: {
        codeSplitting: {
          groups: [
            { name: "react", test: /node_modules[\\/](react|react-dom|scheduler)[\\/]/ },
            { name: "router", test: /node_modules[\\/]react-router[\\/]/ },
            { name: "motion", test: /node_modules[\\/](motion|motion-dom|motion-utils|framer-motion)[\\/]/ },
            { name: "ui", test: /node_modules[\\/](@base-ui|@floating-ui)[\\/]/ },
            { name: "query", test: /node_modules[\\/](@tanstack|openapi-fetch)[\\/]/ },
          ],
        },
      },
    },
  },
  test: {
    pool: "vmThreads",
    environment: "jsdom",
    include: ["src/**/*.test.ts", "mock/**/*.test.ts"],
    env: { TZ: "UTC" },
  },
});
