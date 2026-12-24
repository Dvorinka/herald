// Screenshots of the dashboard for the README and the landing page.
//
//   pnpm screens            (builds, then serves the build with the dev mock)
//
// Writes WebP files to docs/web/screens/: each screen at 1440 x 900, light and
// dark, at 2x, plus a strip of three phone screens. Reduced motion is on, so
// every device is in its final state and reruns give the same pictures.
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";

import { chromium, type Page } from "@playwright/test";
import { preview } from "vite";

const OUT = path.resolve(import.meta.dirname, "../../docs/web/screens");
const PORT = 4319;
const P = "/p/acme-billing";

interface Shot {
  name: string;
  path: string;
  ready: string;
  after?: (page: Page) => Promise<void>;
}

const SCREENS: Shot[] = [
  { name: "overview", path: `${P}/overview`, ready: "attn-card" },
  { name: "emails", path: `${P}/emails`, ready: "emails-table" },
  { name: "email", path: `${P}/emails/em_2xK9fQ7mRw4k`, ready: "timeline" },
  { name: "inbound-message", path: `${P}/inbound/in_5Tg8wQ2nHk3c`, ready: "notice" },
  {
    name: "inbound-raw",
    path: `${P}/inbound/in_5Tg8wQ2nHk3c`,
    ready: "notice",
    after: async (page) => {
      await page.getByTestId("tab-raw").click();
      await page.locator(".raw .hl").first().waitFor();
      // The view jumps to the first bad line; bring its toolbar back to the top instead.
      await page.locator(".rawbar").evaluate((el) => el.scrollIntoView({ block: "start" }));
    },
  },
  { name: "domains", path: `${P}/domains`, ready: "verify" },
  { name: "webhooks", path: `${P}/webhooks`, ready: "inspector" },
  { name: "setup", path: `${P}/setup`, ready: "setup" },
  {
    name: "palette",
    path: `${P}/emails`,
    ready: "emails-table",
    after: async (page) => {
      await page.keyboard.press("Control+k");
      await page.getByPlaceholder("Search emails, open an id, or type a command").waitFor();
    },
  },
];

const PHONES: Shot[] = [
  { name: "overview", path: `${P}/overview`, ready: "attn-card" },
  { name: "email", path: `${P}/emails/em_2xK9fQ7mRw4k`, ready: "timeline" },
  { name: "webhooks", path: `${P}/webhooks`, ready: "inspector" },
];

async function capture(page: Page, base: string, s: Shot, theme: string): Promise<Buffer> {
  await page.goto(`${base}${s.path}?theme=${theme}`);
  await page.getByTestId(s.ready).first().waitFor();
  // Lists hold an SSE stream open by design, so networkidle never fires.
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(400);
  await s.after?.(page);
  await page.waitForTimeout(400);
  return page.screenshot();
}

/** Chrome encodes WebP itself, so no image tool is needed. */
async function webp(page: Page, png: Buffer, quality = 0.8): Promise<Buffer> {
  const url = await page.evaluate(
    async ([b64, q]) => {
      const img = new Image();
      img.src = `data:image/png;base64,${b64}`;
      await img.decode();
      const c = document.createElement("canvas");
      c.width = img.naturalWidth;
      c.height = img.naturalHeight;
      c.getContext("2d")?.drawImage(img, 0, 0);
      return c.toDataURL("image/webp", q);
    },
    [png.toString("base64"), quality] as const,
  );
  return Buffer.from(url.slice(url.indexOf(",") + 1), "base64");
}

async function phoneStrip(page: Page, shots: Buffer[], theme: string): Promise<Buffer> {
  const bg = theme === "dark" ? "#0c0c0c" : "#fafafa";
  const ring = theme === "dark" ? "rgb(255 255 255 / .1)" : "rgb(0 0 0 / .1)";
  const imgs = shots.map((b) => `<img src="data:image/png;base64,${b.toString("base64")}">`).join("");
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.setContent(
    `<body style="margin:0;background:${bg}"><div id="s" style="display:flex;gap:56px;justify-content:center;padding:64px 80px;background:${bg}">${imgs}</div>
     <style>img{width:390px;height:844px;border-radius:28px;box-shadow:0 0 0 1px ${ring}}</style></body>`,
  );
  return page.locator("#s").screenshot();
}

process.env["HERALD_MOCK"] = "1";
const server = await preview({ root: path.resolve(import.meta.dirname, ".."), preview: { port: PORT, strictPort: true } });
const base = `http://localhost:${PORT}`;
const browser = await chromium.launch({ channel: "chrome" });
await mkdir(OUT, { recursive: true });

try {
  for (const theme of ["light", "dark"] as const) {
    const ctx = await browser.newContext({ colorScheme: theme, reducedMotion: "reduce", deviceScaleFactor: 2, viewport: { width: 1440, height: 900 } });
    const page = await ctx.newPage();
    for (const s of SCREENS) {
      const file = path.join(OUT, `${s.name}-${theme}.webp`);
      await writeFile(file, await webp(page, await capture(page, base, s, theme)));
      process.stdout.write(`${path.relative(process.cwd(), file)}\n`);
    }

    const phone = await browser.newContext({ colorScheme: theme, reducedMotion: "reduce", deviceScaleFactor: 2, viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
    const pp = await phone.newPage();
    const shots: Buffer[] = [];
    for (const s of PHONES) shots.push(await capture(pp, base, s, theme));
    const file = path.join(OUT, `phones-${theme}.webp`);
    await writeFile(file, await webp(page, await phoneStrip(page, shots, theme)));
    process.stdout.write(`${path.relative(process.cwd(), file)}\n`);
    await phone.close();
    await ctx.close();
  }
} finally {
  await browser.close();
  await new Promise<void>((done) => server.httpServer.close(() => done()));
}
