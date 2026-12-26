import type { Route, S } from "../shared.ts";
import { HttpError, addSuppression, field, find, isObj, readJson, page, storeFor, suppressionCsvCell, suppressionFields, suppressionTarget } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/suppressions$/, (_m, req, url) => {
    const type = url.searchParams.get("type");
    if (type !== null && type !== "bounce" && type !== "complaint" && type !== "manual") {
      throw new HttpError(400, "invalid_request", "type must be bounce, complaint or manual.");
    }
    const format = url.searchParams.get("format");
    if (format !== null && format !== "csv") {
      throw new HttpError(400, "invalid_request", "format must be csv when given.");
    }
    const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
    if ([...q].length > 200) throw new HttpError(400, "invalid_filter", "q must be at most 200 characters.");
    const scoped = storeFor(req).suppressions.filter(
      (s) => q === "" || [s.address ?? "", s.domain ?? "", s.reason].some((v) => v.toLowerCase().includes(q)),
    );
    const type_counts: Record<typeof scoped[number]["type"], number> = { bounce: 0, complaint: 0, manual: 0, sms: 0, voice: 0 };
    for (const s of scoped) type_counts[s.type] += 1;
    const list = scoped.filter((s) => type === null || s.type === type);
    if (format === "csv") {
      // Full filtered list: cursor/limit do not apply to the export.
      const lines = ["address,domain,type,reason,notes,created_at"];
      for (const s of list) {
        lines.push([s.address ?? "", s.domain ?? "", s.type, s.reason, s.notes ?? "", s.created_at].map(suppressionCsvCell).join(","));
      }
      return [200, `${lines.join("\n")}\n`, "text/csv; charset=utf-8"];
    }
    return [200, { ...page(list, url), type_counts }];
  }],
  ["POST", /^\/v1\/suppressions$/, async (_m, req) => {
    const s = storeFor(req);
    const body = suppressionFields(await readJson(req));
    if (s.suppressions.some((x) => suppressionTarget(x) === suppressionTarget(body))) {
      throw new HttpError(409, "suppression_exists", "That address or domain is already suppressed.");
    }
    return [201, addSuppression(s, body)];
  }],
  ["POST", /^\/v1\/suppressions\/import$/, async (_m, req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const entries = isObj(body) ? field(body, "entries") : undefined;
    if (!Array.isArray(entries) || entries.length === 0 || entries.length > 1000) {
      throw new HttpError(400, "invalid_request", "entries must contain between 1 and 1000 suppressions.");
    }
    let created = 0;
    let existing = 0;
    const seen = new Set<string>();
    const invalid: S["SuppressionImportError"][] = [];
    entries.forEach((raw, index) => {
      let parsed: S["CreateSuppressionRequest"];
      try {
        parsed = suppressionFields(raw);
      } catch (e) {
        if (e instanceof HttpError) invalid.push({ index, code: e.code, message: e.message });
        else throw e;
        return;
      }
      const target = suppressionTarget(parsed);
      if (seen.has(target) || s.suppressions.some((x) => suppressionTarget(x) === target)) {
        existing++;
        return;
      }
      seen.add(target);
      addSuppression(s, parsed);
      created++;
    });
    return [200, { created, existing, invalid } satisfies S["SuppressionImportResult"]];
  }],
  ["GET", /^\/v1\/suppressions\/([\w-]+)$/, ([, id = ""], req) => {
    const sup = storeFor(req).suppressions.find((x) => x.id === id);
    if (!sup) throw new HttpError(404, "not_found", "There is no suppression with that id in this project.");
    return [200, sup];
  }],
  ["DELETE", /^\/v1\/suppressions\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.suppressions, id, "suppression");
    s.suppressions = s.suppressions.filter((x) => x.id !== id);
    return [204, "", "text/plain"];
  }],
];
