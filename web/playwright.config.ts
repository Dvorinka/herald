import { defineConfig, devices } from "@playwright/test";

const PORT = 4317;
const SITE_PORT = 4318;

// The dashboard runs against its production build, served by `vite preview`
// with the dev mock answering /v1 (HERALD_MOCK=1). The landing page runs
// against its own build at /herald/. Uses the system Chrome, so no browser
// download.
export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  fullyParallel: true,
  forbidOnly: Boolean(process.env["CI"]),
  retries: process.env["CI"] ? 1 : 0,
  reporter: process.env["CI"] ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    trace: "retain-on-failure",
    ...devices["Desktop Chrome"],
    channel: "chrome",
  },
  projects: [
    { name: "dashboard", testIgnore: "site.spec.ts", use: { baseURL: `http://localhost:${PORT}` } },
    { name: "site", testMatch: "site.spec.ts", use: { baseURL: `http://localhost:${SITE_PORT}/herald/` } },
  ],
  webServer: [
    {
      command: `pnpm exec vite build && pnpm exec vite preview --port ${PORT} --strictPort`,
      env: { HERALD_MOCK: "1" },
      url: `http://localhost:${PORT}`,
      reuseExistingServer: !process.env["CI"],
      timeout: 180_000,
    },
    {
      command: `pnpm exec vite build --config vite.site.config.ts && pnpm exec vite preview --config vite.site.config.ts --port ${SITE_PORT} --strictPort`,
      url: `http://localhost:${SITE_PORT}/herald/`,
      reuseExistingServer: !process.env["CI"],
      timeout: 180_000,
    },
  ],
});
