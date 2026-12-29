// Screenshots of the dashboard and studio-framed heraldic showcase graphics
// for the README, docs, and landing page.
//
//   pnpm screens            (builds, then serves the build with the dev mock)
//
// Writes:
//   docs/web/screens/<name>-{light,dark}.webp   1440x900 @ 2x raw captures
//   docs/web/screens/phones-{light,dark}.webp   3-phone responsive strip
//   docs/web/screens/connect-mobile-{light,dark}.webp  390x844 Connect capture
//   assets/hero-showcase-{light,dark}.webp      1600x920 hero composition
//   assets/hero.png                             1600x920 dark PNG fallback
//   docs/web/showcase/<card>-{light,dark}.webp  1600x1000 studio cards
//
// Reduced motion is on so every device is captured in its settled state.
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";

import { chromium, type Browser, type Page } from "@playwright/test";
import { preview } from "vite";

const SCREENS_OUT = path.resolve(import.meta.dirname, "../../docs/web/screens");
const SHOWCASE_OUT = path.resolve(import.meta.dirname, "../../docs/web/showcase");
const ASSETS_OUT = path.resolve(import.meta.dirname, "../../assets");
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
  { name: "analytics", path: `${P}/analytics`, ready: "analytics-totals" },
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
      await page.locator(".rawbar").evaluate((el) => el.scrollIntoView({ block: "start" }));
    },
  },
  { name: "domains", path: `${P}/domains`, ready: "verify" },
  { name: "connect", path: `${P}/connect`, ready: "connect-page" },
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
  { name: "sms-conversations", path: `${P}/sms/conversations`, ready: "sms-conversations-layout" },
  { name: "sms-senders", path: `${P}/sms/senders`, ready: "sms-senders-table" },
  { name: "sms-lookup", path: `${P}/sms/lookup`, ready: "sms-lookup-form" },
  { name: "voice", path: `${P}/voice`, ready: "voice-calls-table" },
  { name: "voice-senders", path: `${P}/voice/senders`, ready: "voice-senders-table" },
  { name: "voice-inbound", path: `${P}/voice/inbound`, ready: "voice-inbound-table" },
  { name: "verifications", path: `${P}/verifications`, ready: "verifications-table" },
  { name: "playground", path: `${P}/playground`, ready: "playground" },
  { name: "settings-sovereignty", path: `${P}/settings?tab=sovereignty`, ready: "posture-panel" },
  { name: "costs", path: `${P}/costs`, ready: "costs-totals" },
];

const PHONES: Shot[] = [
  { name: "overview", path: `${P}/overview`, ready: "attn-card" },
  { name: "email", path: `${P}/emails/em_2xK9fQ7mRw4k`, ready: "timeline" },
  { name: "sms-conversations", path: `${P}/sms/conversations`, ready: "sms-conversations-layout" },
];

const MARK_SVG = (fill: string, size: number) =>
  `<svg width="${size}" height="${Math.round(size * 0.62)}" viewBox="53 139 383 239" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
    <g fill="${fill}" transform="rotate(-9 256 256)">
      <path d="M148 252.0 L274 252.0 L274 352.0 L211.0 294.0 L148 352.0 Z"/>
      <rect x="64" y="218.0" width="234" height="40" rx="20.0"/>
      <path d="M290 219.0 C 348.5 215.44, 391.4 186.8, 420 174.0 Q 432.8 238, 420 302.0 C 391.4 289.2, 348.5 260.56, 290 257.0 Z"/>
    </g>
  </svg>`;

const TINCTURES = ["#1a9651", "#2d6be4", "#b57800", "#de3b30", "#8e55e6", "#111111", "#d4d4cf"];

interface ThemeTokens {
  bg: string;
  bgSoft: string;
  ink: string;
  muted: string;
  subtle: string;
  line: string;
  lineStrong: string;
  chrome: string;
  chromeBar: string;
  dot: string;
  shadow: string;
  shadowFront: string;
  pillBg: string;
  ditherRgb: string;
  phoneBezel: string;
  phoneRim: string;
  islandBg: string;
}

const TOKENS: Record<"light" | "dark", ThemeTokens> = {
  light: {
    bg: "#f5f5f3",
    bgSoft: "#ffffff",
    ink: "#111111",
    muted: "#525252",
    subtle: "#6e6e6a",
    line: "rgba(17,17,17,0.10)",
    lineStrong: "rgba(17,17,17,0.18)",
    chrome: "#ffffff",
    chromeBar: "#fafaf8",
    dot: "rgba(17,17,17,0.18)",
    shadow: "0 24px 60px rgba(17,17,17,0.12), 0 6px 18px rgba(17,17,17,0.06), 0 0 0 1px rgba(17,17,17,0.09)",
    shadowFront: "0 34px 86px rgba(17,17,17,0.18), 0 10px 26px rgba(17,17,17,0.09), 0 0 0 1px rgba(17,17,17,0.11)",
    pillBg: "rgba(17,17,17,0.045)",
    ditherRgb: "17,17,17",
    phoneBezel: "#141414",
    phoneRim: "rgba(255,255,255,0.18)",
    islandBg: "#ffffff",
  },
  dark: {
    bg: "#0b0b0c",
    bgSoft: "#141416",
    ink: "#f4f4f1",
    muted: "#b3b3ae",
    subtle: "#868681",
    line: "rgba(255,255,255,0.09)",
    lineStrong: "rgba(255,255,255,0.16)",
    chrome: "#111113",
    chromeBar: "#17171a",
    dot: "rgba(255,255,255,0.22)",
    shadow: "0 26px 70px rgba(0,0,0,0.58), 0 8px 24px rgba(0,0,0,0.4), 0 0 0 1px rgba(255,255,255,0.10)",
    shadowFront: "0 36px 96px rgba(0,0,0,0.72), 0 12px 32px rgba(0,0,0,0.5), 0 0 0 1px rgba(255,255,255,0.14)",
    pillBg: "rgba(255,255,255,0.06)",
    ditherRgb: "244,244,241",
    phoneBezel: "#050506",
    phoneRim: "rgba(255,255,255,0.22)",
    islandBg: "#121214",
  },
};

function ditherScript(rgb: string, ox: number, oy: number, angleRad: number, spreadRad: number, maxAlpha: number): string {
  return `
    (() => {
      const c = document.getElementById('dither-bg');
      if (!c) return;
      const ctx = c.getContext('2d');
      if (!ctx) return;
      const w = c.width, h = c.height;
      const bayer = [
         0, 32,  8, 40,  2, 34, 10, 42,
        48, 16, 56, 24, 50, 18, 58, 26,
        12, 44,  4, 36, 14, 46,  6, 38,
        60, 28, 52, 20, 62, 30, 54, 22,
         3, 35, 11, 43,  1, 33,  9, 41,
        51, 19, 59, 27, 49, 17, 57, 25,
        15, 47,  7, 39, 13, 45,  5, 37,
        63, 31, 55, 23, 61, 29, 53, 21
      ];
      const cell = 6;
      const cosA = Math.cos(${angleRad}), sinA = Math.sin(${angleRad});
      for (let y = 0; y < h; y += cell) {
        for (let x = 0; x < w; x += cell) {
          const dx = x - ${ox};
          const dy = y - ${oy};
          const dist = Math.hypot(dx, dy);
          if (dist < 40 || dist > 1350) continue;
          const dot = (dx * cosA + dy * sinA) / dist;
          const theta = Math.acos(Math.max(-1, Math.min(1, dot)));
          if (theta > ${spreadRad}) continue;
          const angFade = 1 - Math.pow(theta / ${spreadRad}, 1.5);
          const distFade = Math.max(0, 1 - dist / 1320);
          const wave = 0.52 + 0.48 * Math.sin(dist / 36);
          const intensity = angFade * distFade * wave;
          const threshold = (bayer[((y / cell) & 7) * 8 + ((x / cell) & 7)] + 0.5) / 64;
          if (intensity > threshold * 0.85) {
            ctx.fillStyle = 'rgba(${rgb}, ' + (${maxAlpha} * (0.35 + 0.65 * intensity)).toFixed(3) + ')';
            ctx.fillRect(x, y, 2, 2);
          }
        }
      }
    })();
  `;
}

function bordureBar(height = 4): string {
  const segs = TINCTURES.map((c) => `<i style="flex:1;background:${c}"></i>`).join("");
  return `<div style="display:flex;width:100%;height:${height}px;overflow:hidden">${segs}</div>`;
}

function windowFrame(imgB64: string, route: string, t: ThemeTokens, opts: { front?: boolean; style?: string; aspect?: string }): string {
  const shadow = opts.front ? t.shadowFront : t.shadow;
  const aspect = opts.aspect ?? "16 / 10";
  return `
    <div style="position:absolute;border-radius:16px;overflow:hidden;background:${t.chrome};box-shadow:${shadow};${opts.style ?? ""}">
      <div style="display:flex;align-items:center;gap:12px;height:30px;padding:0 12px;background:${t.chromeBar};border-bottom:1px solid ${t.line}">
        <div style="display:flex;gap:6px">
          <i style="width:8px;height:8px;border-radius:99px;background:${t.dot}"></i>
          <i style="width:8px;height:8px;border-radius:99px;background:${t.dot}"></i>
          <i style="width:8px;height:8px;border-radius:99px;background:${t.dot}"></i>
        </div>
        <div style="margin-inline:auto;font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:10.5px;letter-spacing:0.02em;color:${t.muted};background:${t.pillBg};border:1px solid ${t.line};padding:2px 10px;border-radius:999px;white-space:nowrap">${route}</div>
        <div style="width:36px"></div>
      </div>
      <div style="width:100%;aspect-ratio:${aspect};overflow:hidden;background:${t.chrome}">
        <img src="data:image/png;base64,${imgB64}" style="width:100%;height:100%;object-fit:cover;object-position:top left;display:block" />
      </div>
    </div>
  `;
}

function phoneFrame(imgB64: string, t: ThemeTokens, opts: { style?: string; front?: boolean }): string {
  const shadow = opts.front ? t.shadowFront : t.shadow;
  return `
    <div style="position:absolute;padding:9px;border-radius:36px;background:${t.phoneBezel};box-shadow:inset 0 0 0 1px ${t.phoneRim}, ${shadow};${opts.style ?? ""}">
      <div style="position:relative;border-radius:27px;overflow:hidden;background:${t.chrome};width:100%;height:100%">
        <img src="data:image/png;base64,${imgB64}" style="width:100%;height:100%;object-fit:cover;object-position:top center;display:block" />
      </div>
    </div>
  `;
}

function studioShell(width: number, height: number, t: ThemeTokens, inner: string, dither: string): string {
  return `
    <div id="studio" style="position:relative;width:${width}px;height:${height}px;overflow:hidden;background:${t.bg};color:${t.ink};font-family:'Inter Variable','Inter',system-ui,-apple-system,sans-serif;-webkit-font-smoothing:antialiased">
      ${bordureBar(4)}
      <div style="position:absolute;inset:0;background-image:linear-gradient(to right,${t.line} 1px,transparent 1px),linear-gradient(to bottom,${t.line} 1px,transparent 1px);background-size:80px 80px;mask-image:radial-gradient(ellipse at 55% 48%, rgba(0,0,0,0.45), transparent 78%);pointer-events:none"></div>
      <canvas id="dither-bg" width="${width}" height="${height}" style="position:absolute;inset:0;pointer-events:none"></canvas>
      ${inner}
      <script data-studio>${dither}</script>
    </div>
  `;
}

function buildHeroHTML(theme: "light" | "dark", imgs: Record<string, string>, phones: Record<string, string>): string {
  const t = TOKENS[theme];
  const w = 1600;
  const h = 920;
  const specs = ["ONE GO BINARY", "POSTGRESQL OUTBOX", "EMAIL + SMS + VOICE + OTP + PUSH", "32 MCP TOOLS", "MIT LICENSE"];
  const pills = specs
    .map(
      (s) =>
        `<span style="font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:10.5px;letter-spacing:0.06em;color:${t.muted};border:1px solid ${t.lineStrong};background:${t.pillBg};padding:5px 10px;border-radius:999px;white-space:nowrap">${s}</span>`,
    )
    .join("");

  const inner = `
    <div style="position:relative;z-index:2;display:grid;grid-template-rows:auto 1fr auto;height:${h - 4}px;padding:40px 56px 34px">
      <div style="display:flex;align-items:center;justify-content:space-between;gap:24px">
        <div style="display:flex;align-items:center;gap:14px">
          ${MARK_SVG(t.ink, 52)}
          <span style="font-size:28px;font-weight:700;letter-spacing:-0.04em">herald</span>
          <span style="font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;letter-spacing:0.08em;color:${t.subtle};border:1px solid ${t.lineStrong};padding:3px 9px;border-radius:999px;margin-left:4px">main</span>
        </div>
        <div style="display:flex;gap:8px;align-items:center">
          <span style="font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;letter-spacing:0.06em;color:${t.subtle}">STORED BEFORE ACKNOWLEDGED</span>
        </div>
      </div>

      <div style="position:relative;display:grid;grid-template-columns:460px 1fr;gap:36px;align-items:center;min-height:0">
        <div style="display:grid;gap:22px;padding-bottom:18px">
          <div style="display:inline-flex;align-items:center;gap:8px;font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;letter-spacing:0.12em;text-transform:uppercase;color:${t.subtle}">
            <span style="display:inline-block;width:18px;height:1px;background:${t.ink}"></span>
            SELF-HOSTED MESSAGING CONTROL PLANE
          </div>
          <h1 style="margin:0;font-size:56px;line-height:0.98;font-weight:650;letter-spacing:-0.045em;color:${t.ink}">
            Every message.<br/>Every channel.<br/>Yours to run.
          </h1>
          <p style="margin:0;font-size:17px;line-height:1.48;color:${t.muted};max-width:420px">
            Transactional email, raw RFC822 inbound, two-way SMS and voice calls, cross-channel OTP verification, push notifications, webhooks, and cost telemetry in a single binary and Postgres.
          </p>
          <div style="display:flex;flex-wrap:wrap;gap:8px;padding-top:4px">${pills}</div>
        </div>

        <div style="position:relative;height:660px">
          ${windowFrame(imgs["overview"]!, "GET /v1/overview", t, {
            front: false,
            style: "left:10px;top:38px;width:850px;",
          })}
          ${windowFrame(imgs["sms-conversations"]!, "GET /v1/sms/conversations", t, {
            front: true,
            style: "right:-18px;bottom:22px;width:620px;",
          })}
          ${phoneFrame(phones["email"]!, t, {
            front: true,
            style: "left:-34px;bottom:8px;width:214px;height:444px;",
          })}
        </div>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;border-top:1px solid ${t.line};padding-top:14px;font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;color:${t.subtle};letter-spacing:0.04em">
        <span>herald.tdvorak.dev</span>
        <span>OpenAPI 3.1 contract-first &middot; Go 1.27 &middot; React 19 &middot; EN + CS &middot; WCAG 2.2 AA</span>
        <span>github.com/Dvorinka/herald</span>
      </div>
    </div>
  `;
  return studioShell(w, h, t, inner, ditherScript(t.ditherRgb, 110, 140, 0.25, 0.9, theme === "dark" ? 0.19 : 0.14));
}

interface CardSpec {
  id: string;
  folio: string;
  tag: string;
  title: string;
  subtitle: string;
  footerLeft: string;
  footerRight: string;
  dither: [number, number, number, number];
  stage: (t: ThemeTokens, imgs: Record<string, string>, phones: Record<string, string>) => string;
}

const CARDS: CardSpec[] = [
  {
    id: "overview",
    folio: "01",
    tag: "OVERVIEW",
    title: "State first, raw evidence one click away",
    subtitle: "24-hour delivery volume, bounce and complaint rates, and attention notices on one calm monochrome surface.",
    footerLeft: "GET /v1/overview · GET /v1/stats",
    footerRight: "Tincture hatches stay readable in grayscale",
    dither: [1480, 120, Math.PI - 0.55, 0.85],
    stage: (t, imgs) => `
      ${windowFrame(imgs["overview"]!, "GET /v1/overview", t, {
        front: true,
        style: "left:50%;top:14px;transform:translateX(-50%);width:1060px;",
      })}
    `,
  },
  {
    id: "email-inbound",
    folio: "02",
    tag: "EMAIL + INBOUND RAW",
    title: "Stored byte for byte before 202",
    subtitle: "Provider outcome timeline beside the verbatim RFC822 message verified against its ingest SHA-256 digest.",
    footerLeft: "POST /v1/emails · POST /v1/inbound · GET /v1/inbound/{id}/raw",
    footerRight: "HTTPS push, Port 25 MX, IMAP, JMAP, Gmail, Graph",
    dither: [120, 760, -0.45, 0.8],
    stage: (t, imgs) => `
      ${windowFrame(imgs["inbound-raw"]!, "GET /v1/inbound/{id}/raw", t, {
        front: false,
        style: "right:0;top:14px;width:930px;",
      })}
      ${windowFrame(imgs["email"]!, "GET /v1/emails/{id}", t, {
        front: true,
        style: "left:0;bottom:14px;width:930px;",
      })}
    `,
  },
  {
    id: "sms",
    folio: "03",
    tag: "TWO-WAY SMS + MMS",
    title: "Conversations, webhooks, and seven sender kinds",
    subtitle: "Grouped outbound and inbound threads with opt-out guard, GSM-7/UCS-2 segment counter, and verified DLR routes.",
    footerLeft: "GET /v1/sms/conversations · POST /v1/sms/messages · ?wait=30",
    footerRight: "Twilio, Plivo, Telnyx, Vonage, SNS, HTTP, Android",
    dither: [1480, 720, Math.PI + 0.45, 0.85],
    stage: (t, imgs) => `
      ${windowFrame(imgs["sms-senders"]!, "GET /v1/sms/senders", t, {
        front: false,
        style: "left:0;top:12px;width:880px;",
      })}
      ${windowFrame(imgs["sms-conversations"]!, "GET /v1/sms/conversations", t, {
        front: true,
        style: "right:0;bottom:12px;width:960px;",
      })}
    `,
  },
  {
    id: "deliverability-costs",
    folio: "04",
    tag: "DELIVERABILITY + COSTS",
    title: "Live DNS checks and honest spend math",
    subtitle: "Exact SPF, DKIM, DMARC and return-path verification paired with editable per-1,000 provider cost modeling.",
    footerLeft: "GET /v1/domains · GET /v1/stats?group_by=provider",
    footerRight: "BYO provider per domain, zero Herald markup",
    dither: [120, 120, 0.45, 0.8],
    stage: (t, imgs) => `
      ${windowFrame(imgs["domains"]!, "GET /v1/domains/{id}/verify", t, {
        front: false,
        style: "left:0;top:14px;width:920px;",
      })}
      ${windowFrame(imgs["costs"]!, "GET /v1/stats?group_by=provider", t, {
        front: true,
        style: "right:0;bottom:14px;width:920px;",
      })}
    `,
  },
  {
    id: "webhooks-palette",
    folio: "05",
    tag: "WEBHOOKS + COMMAND PALETTE",
    title: "Signed retries and keyboard-first operations",
    subtitle: "Standard Webhooks HMAC delivery with 28-hour backoff countdown and a palette naming every API call it runs.",
    footerLeft: "GET /v1/webhooks · webhook-signature: v1,...",
    footerRight: "Ctrl+K reaches every screen and resource",
    dither: [1480, 120, Math.PI - 0.5, 0.82],
    stage: (t, imgs) => `
      ${windowFrame(imgs["webhooks"]!, "GET /v1/webhooks/{id}/deliveries", t, {
        front: false,
        style: "left:0;top:14px;width:940px;",
      })}
      ${windowFrame(imgs["palette"]!, "Ctrl+K · Command Palette", t, {
        front: true,
        style: "right:0;bottom:14px;width:860px;",
      })}
    `,
  },
  {
    id: "voice-verifications",
    folio: "07",
    tag: "VOICE + VERIFICATIONS + SOVEREIGNTY",
    title: "Programmable voice and cross-channel OTP",
    subtitle: "Call state, DNC checks and recording proxying alongside email, SMS and voice verification challenges and a live self-hosting posture.",
    footerLeft: "POST /v1/voice/calls · POST /v1/verifications · GET /v1/instance/posture",
    footerRight: "DNC before every dial · 32 MCP tools · Go/TS/Python SDKs",
    dither: [820, 900, Math.PI / 2, 0.9],
    stage: (t, imgs) => `
      ${windowFrame(imgs["voice"]!, "GET /v1/voice/calls", t, {
        front: false,
        style: "left:0;top:14px;width:910px;",
      })}
      ${windowFrame(imgs["verifications"]!, "GET /v1/verifications", t, {
        front: true,
        style: "right:0;top:64px;width:860px;",
      })}
      ${windowFrame(imgs["settings-sovereignty"]!, "GET /v1/instance/posture", t, {
        front: true,
        style: "right:120px;bottom:12px;width:720px;",
      })}
    `,
  },
  {
    id: "mobile",
    folio: "06",
    tag: "MOBILE · 390 PX",
    title: "Composed for a phone, not squeezed onto one",
    subtitle: "Overview telemetry, email delivery timelines, and two-way SMS conversations at true mobile proportions.",
    footerLeft: "390 x 844 viewport · touch-safe targets",
    footerRight: "EN + CS · Light & Dark · WCAG 2.2 AA",
    dither: [800, 920, -Math.PI / 2, 1.05],
    stage: (t, _imgs, phones) => `
      ${phoneFrame(phones["overview"]!, t, {
        front: false,
        style: "left:156px;top:38px;width:302px;height:626px;",
      })}
      ${phoneFrame(phones["email"]!, t, {
        front: true,
        style: "left:50%;top:10px;transform:translateX(-50%);width:316px;height:654px;",
      })}
      ${phoneFrame(phones["sms-conversations"]!, t, {
        front: false,
        style: "right:156px;top:38px;width:302px;height:626px;",
      })}
    `,
  },
];

function buildCardHTML(card: CardSpec, theme: "light" | "dark", imgs: Record<string, string>, phones: Record<string, string>): string {
  const t = TOKENS[theme];
  const w = 1600;
  const h = 1000;
  const [ox, oy, ang, spread] = card.dither;
  const inner = `
    <div style="position:relative;z-index:2;display:grid;grid-template-rows:auto 1fr auto;gap:22px;height:${h - 4}px;padding:38px 56px 28px">
      <div style="display:flex;align-items:flex-end;justify-content:space-between;gap:32px">
        <div style="display:grid;gap:8px;max-width:980px">
          <div style="display:flex;align-items:center;gap:10px;font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;letter-spacing:0.12em;color:${t.subtle}">
            <span style="display:inline-flex;align-items:center;justify-content:center;padding:2px 8px;border-radius:4px;border:1px solid ${t.lineStrong};background:${t.pillBg};color:${t.ink};font-weight:500">${card.folio}</span>
            <span>${card.tag}</span>
          </div>
          <h2 style="margin:0;font-size:36px;line-height:1.08;font-weight:650;letter-spacing:-0.035em;color:${t.ink}">${card.title}</h2>
          <p style="margin:0;font-size:15.5px;line-height:1.45;color:${t.muted}">${card.subtitle}</p>
        </div>
        <div style="display:flex;align-items:center;gap:10px;padding-bottom:6px;flex-shrink:0">
          ${MARK_SVG(t.ink, 36)}
          <span style="font-size:18px;font-weight:700;letter-spacing:-0.03em">herald</span>
        </div>
      </div>

      <div style="position:relative;min-height:0">${card.stage(t, imgs, phones)}</div>

      <div style="display:flex;align-items:center;justify-content:space-between;border-top:1px solid ${t.line};padding-top:12px;font-family:'IBM Plex Mono',ui-monospace,monospace;font-size:11px;letter-spacing:0.03em;color:${t.subtle}">
        <span>${card.footerLeft}</span>
        <span>${card.footerRight}</span>
      </div>
    </div>
  `;
  return studioShell(w, h, t, inner, ditherScript(t.ditherRgb, ox, oy, ang, spread, theme === "dark" ? 0.16 : 0.12));
}

async function capture(page: Page, base: string, s: Shot, theme: string): Promise<Buffer> {
  const sep = s.path.includes("?") ? "&" : "?";
  await page.goto(`${base}${s.path}${sep}theme=${theme}`);
  await page.getByTestId(s.ready).first().waitFor();
  // Lists hold an SSE stream open by design, so networkidle never fires.
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(400);
  await s.after?.(page);
  await page.waitForTimeout(400);
  return page.screenshot();
}

/** Chrome encodes WebP itself, so no external image library is needed. */
async function webp(page: Page, png: Buffer, quality = 0.84): Promise<Buffer> {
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

async function renderStudio(page: Page, base: string, width: number, height: number, html: string): Promise<Buffer> {
  // Navigate once to the app origin so bundled Inter Variable and IBM Plex Mono
  // @font-face rules stay active when we swap document.body.
  if (!page.url().startsWith(base)) {
    await page.goto(`${base}${P}/overview`);
    await page.evaluate(() => document.fonts.ready);
  }
  await page.setViewportSize({ width, height });
  await page.evaluate((markup) => {
    document.body.style.margin = "0";
    document.body.style.padding = "0";
    document.body.style.overflow = "hidden";
    document.body.innerHTML = markup;
    const scriptEl = document.querySelector("script[data-studio]");
    if (scriptEl && scriptEl.textContent) {
      new Function(scriptEl.textContent)();
    }
  }, html);
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(80);
  return page.locator("#studio").screenshot();
}

async function launchBrowser(): Promise<Browser> {
  try {
    return await chromium.launch({ channel: "chrome" });
  } catch {
    return await chromium.launch();
  }
}

process.env["HERALD_MOCK"] = "1";
const server = await preview({ root: path.resolve(import.meta.dirname, ".."), preview: { port: PORT, strictPort: true } });
const base = `http://localhost:${PORT}`;
const browser = await launchBrowser();
await mkdir(SCREENS_OUT, { recursive: true });
await mkdir(SHOWCASE_OUT, { recursive: true });
await mkdir(ASSETS_OUT, { recursive: true });

try {
  for (const theme of ["light", "dark"] as const) {
    const ctx = await browser.newContext({ colorScheme: theme, reducedMotion: "reduce", deviceScaleFactor: 2, viewport: { width: 1440, height: 900 } });
    const page = await ctx.newPage();
    const rawScreens: Record<string, string> = {};
    for (const s of SCREENS) {
      const png = await capture(page, base, s, theme);
      rawScreens[s.name] = png.toString("base64");
      const file = path.join(SCREENS_OUT, `${s.name}-${theme}.webp`);
      await writeFile(file, await webp(page, png, 0.8));
      process.stdout.write(`${path.relative(process.cwd(), file)}\n`);
    }

    const phone = await browser.newContext({ colorScheme: theme, reducedMotion: "reduce", deviceScaleFactor: 2, viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
    const pp = await phone.newPage();
    const phoneBufs: Buffer[] = [];
    const rawPhones: Record<string, string> = {};
    for (const s of PHONES) {
      const png = await capture(pp, base, s, theme);
      phoneBufs.push(png);
      rawPhones[s.name] = png.toString("base64");
    }
    const stripFile = path.join(SCREENS_OUT, `phones-${theme}.webp`);
    await writeFile(stripFile, await webp(page, await phoneStrip(page, phoneBufs, theme), 0.8));
    process.stdout.write(`${path.relative(process.cwd(), stripFile)}\n`);
    const connectMobilePng = await capture(pp, base, { name: "connect", path: `${P}/connect`, ready: "connect-page" }, theme);
    const connectMobileFile = path.join(SCREENS_OUT, `connect-mobile-${theme}.webp`);
    await writeFile(connectMobileFile, await webp(page, connectMobilePng, 0.8));
    process.stdout.write(`${path.relative(process.cwd(), connectMobileFile)}\n`);
    await phone.close();
    await ctx.close();

    // Render studio showcase graphics in a clean 1x context with bundled fonts.
    const studioCtx = await browser.newContext({ colorScheme: theme, reducedMotion: "reduce", deviceScaleFactor: 1, viewport: { width: 1600, height: 1000 } });
    const sp = await studioCtx.newPage();

    const heroPng = await renderStudio(sp, base, 1600, 920, buildHeroHTML(theme, rawScreens, rawPhones));
    const heroFile = path.join(ASSETS_OUT, `hero-showcase-${theme}.webp`);
    await writeFile(heroFile, await webp(sp, heroPng, 0.86));
    process.stdout.write(`${path.relative(process.cwd(), heroFile)}\n`);
    if (theme === "dark") {
      const fallback = path.join(ASSETS_OUT, "hero.png");
      await writeFile(fallback, heroPng);
      process.stdout.write(`${path.relative(process.cwd(), fallback)}\n`);
    }

    for (const card of CARDS) {
      const cardPng = await renderStudio(sp, base, 1600, 1000, buildCardHTML(card, theme, rawScreens, rawPhones));
      const cardFile = path.join(SHOWCASE_OUT, `${card.id}-${theme}.webp`);
      await writeFile(cardFile, await webp(sp, cardPng, 0.86));
      process.stdout.write(`${path.relative(process.cwd(), cardFile)}\n`);
    }
    await studioCtx.close();
  }
} finally {
  await browser.close();
  await new Promise<void>((done) => server.httpServer.close(() => done()));
}
