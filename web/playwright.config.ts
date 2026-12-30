import { execFileSync } from "node:child_process";
import { defineConfig, devices } from "@playwright/test";

// Self-hosted CI runners can share host networking, so fixed ports collide
// between concurrent jobs. Pick free ports once in the main process; workers
// re-evaluate this file but inherit the env, so they see the same ports.
// HERALD_E2E_PORT / HERALD_E2E_SITE_PORT pin them when needed.
function freePort(): string {
  return execFileSync(process.execPath, [
    "-e",
    "const s=require('net').createServer();s.listen(0,'127.0.0.1',()=>{process.stdout.write(String(s.address().port));s.close()})",
  ]).toString();
}
process.env["HERALD_E2E_PORT"] ??= freePort();
while (!process.env["HERALD_E2E_SITE_PORT"] || process.env["HERALD_E2E_SITE_PORT"] === process.env["HERALD_E2E_PORT"]) {
  process.env["HERALD_E2E_SITE_PORT"] = freePort();
}
const PORT = Number(process.env["HERALD_E2E_PORT"]);
const SITE_PORT = Number(process.env["HERALD_E2E_SITE_PORT"]);

// The dashboard runs against its production build, served by `vite preview`
// with the dev mock answering /v1 (HERALD_MOCK=1). The landing page runs
// against its own build at /. Uses the system Chrome, so no browser
// download.
export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  // Shared self-hosted runners can take longer than the 5s default to paint a
  // lazy route after a cold Vite preview compile.
  expect: { timeout: 15_000 },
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
    { name: "site", testMatch: "site.spec.ts", use: { baseURL: `http://localhost:${SITE_PORT}/` } },
  ],
  webServer: [
    {
      command: `node ./node_modules/vite/bin/vite.js build && node ./node_modules/vite/bin/vite.js preview --port ${PORT} --strictPort`,
      env: { HERALD_MOCK: "1", HERALD_API_URL: "" },
      url: `http://localhost:${PORT}`,
      reuseExistingServer: !process.env["CI"],
      timeout: 180_000,
    },
    {
      command: `node ./node_modules/vite/bin/vite.js build --config vite.site.config.ts && node ./node_modules/vite/bin/vite.js preview --config vite.site.config.ts --port ${SITE_PORT} --strictPort`,
      url: `http://localhost:${SITE_PORT}/`,
      reuseExistingServer: !process.env["CI"],
      timeout: 180_000,
    },
  ],
});
