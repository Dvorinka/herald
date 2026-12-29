import type { Route, S } from "../shared.ts";
import { iso, newId } from "../data.ts";
import { HttpError, find, readJson, storeFor, strValue } from "../shared.ts";

const CATEGORIES = new Set(["hosting", "provider", "software", "domain", "other"]);
const RANGES = new Set(["24h", "7d", "30d"]);

function parseRange(url: URL): "24h" | "7d" | "30d" {
  const raw = url.searchParams.get("range");
  if (raw !== null && !RANGES.has(raw)) throw new HttpError(400, "invalid_filter", "range must be 24h, 7d or 30d.");
  return raw === "7d" || raw === "30d" ? raw : "24h";
}

function overview(store: ReturnType<typeof storeFor>, range: "24h" | "7d" | "30d"): S["CostOverview"] {
  const now = Date.now();
  const bucketMs = range === "24h" ? 3_600_000 : 86_400_000;
  const count = range === "24h" ? 24 : range === "7d" ? 7 : 30;
  const boundary = range === "24h" ? Math.floor(now / bucketMs) * bucketMs : Math.floor(now / bucketMs) * bucketMs;
  const starts = Array.from({ length: count }, (_, i) => boundary - (count - 1 - i) * bucketMs);
  const start = starts[0] ?? boundary;
  const end = boundary + bucketMs;
  const buckets = starts.map((t) => ({ start: iso(t), email_sent: 0, email_delivered: 0, sms_messages: 0, sms_delivered: 0 }));
  const emailGroups = new Map<string, S["CostOverview"]["email"]["groups"][number]>();
  const smsGroups = new Map<string, S["CostOverview"]["sms"]["groups"][number]>();

  for (const e of store.emails) {
    if (e.status === "test" || e.status === "scheduled" || e.status === "queued" || !e.provider) continue;
    for (const ev of store.events.get(e.id) ?? []) {
      const at = Date.parse(ev.created_at);
      if (at < start || at >= end) continue;
      const idx = Math.floor((at - start) / bucketMs);
      const bucket = buckets[idx];
      if (!bucket) continue;
      if (ev.type === "email.sent") {
        bucket.email_sent += 1;
        const g = emailGroups.get(e.provider) ?? { key: e.provider, messages: 0, delivered: 0 };
        g.messages += 1;
        emailGroups.set(e.provider, g);
      } else if (ev.type === "email.delivered") {
        bucket.email_delivered += 1;
        const g = emailGroups.get(e.provider) ?? { key: e.provider, messages: 0, delivered: 0 };
        g.delivered += 1;
        emailGroups.set(e.provider, g);
      }
    }
  }
  for (const m of store.smsMessages) {
    if (!["sent", "delivered", "failed"].includes(m.status)) continue;
    const at = Date.parse(m.created_at);
    if (at < start || at >= end) continue;
    const idx = Math.floor((at - start) / bucketMs);
    const bucket = buckets[idx];
    if (!bucket) continue;
    bucket.sms_messages += 1;
    if (m.status === "delivered") bucket.sms_delivered += 1;
    const kind = store.smsSenders.find((s) => s.id === m.sender_id)?.kind ?? "unknown";
    const g = smsGroups.get(kind) ?? { key: kind, messages: 0, delivered: 0 };
    g.messages += 1;
    if (m.status === "delivered") g.delivered += 1;
    smsGroups.set(kind, g);
  }
  const emailList = [...emailGroups.values()].toSorted((a, b) => a.key.localeCompare(b.key));
  const smsList = [...smsGroups.values()].toSorted((a, b) => a.key.localeCompare(b.key));
  const manual = [...store.costEntries].toSorted((a, b) => a.created_at.localeCompare(b.created_at));
  return {
    range,
    email: {
      messages: emailList.reduce((sum, g) => sum + g.messages, 0),
      delivered: emailList.reduce((sum, g) => sum + g.delivered, 0),
      groups: emailList,
    },
    sms: {
      messages: smsList.reduce((sum, g) => sum + g.messages, 0),
      delivered: smsList.reduce((sum, g) => sum + g.delivered, 0),
      groups: smsList,
    },
    manual_entries: manual,
    manual_monthly_total: manual.reduce((sum, e) => sum + e.amount_usd, 0),
    buckets,
  };
}

function parseEntry(v: unknown) {
  if (!v || typeof v !== "object" || Array.isArray(v)) throw new HttpError(400, "invalid_json", "Expected a JSON object.");
  const label = strValue(v, "label").trim();
  const rawCategory = strValue(v, "category").trim().toLowerCase();
  const category = rawCategory || "other";
  const amountRaw = Reflect.get(v, "amount_usd");
  const amount = typeof amountRaw === "number" ? amountRaw : Number.NaN;
  if (!label || label.length > 80 || !CATEGORIES.has(category)) throw new HttpError(400, "invalid_request", "Provide a label (up to 80 characters), a valid category and a non-negative amount in USD.");
  if (!Number.isFinite(amount) || amount < 0 || amount > 1_000_000) throw new HttpError(400, "invalid_request", "Provide a label (up to 80 characters), a valid category and a non-negative amount in USD.");
  return { label, category, amount_usd: Math.round(amount * 100) / 100 };
}

export const routes: Route[] = [
  ["GET", /^\/v1\/costs$/, (_m, req, url) => [200, overview(storeFor(req), parseRange(url))]],
  ["POST", /^\/v1\/costs\/entries$/, async (_m, req) => {
    const store = storeFor(req);
    const input = parseEntry(await readJson(req));
    const now = iso(Date.now());
    const entry: S["CostEntry"] = { id: newId("cst_"), ...input, created_at: now, updated_at: now };
    store.costEntries.push(entry);
    return [201, entry];
  }],
  ["PATCH", /^\/v1\/costs\/entries\/([\w-]+)$/, async ([, id = ""], req) => {
    const store = storeFor(req);
    const entry = find(store.costEntries, id, "Cost entry");
    const input = parseEntry(await readJson(req));
    entry.label = input.label;
    entry.category = input.category;
    entry.amount_usd = input.amount_usd;
    entry.updated_at = iso(Date.now());
    return [200, entry];
  }],
  ["DELETE", /^\/v1\/costs\/entries\/([\w-]+)$/, ([, id = ""], req) => {
    const store = storeFor(req);
    find(store.costEntries, id, "Cost entry");
    store.costEntries = store.costEntries.filter((e) => e.id !== id);
    return [204, ""];
  }],
];
