import type { TemplateRecord } from "../data.ts";
import type { Route, S } from "../shared.ts";
import { addEmail, iso, newId, templateOut, templateSummary, templateVersion } from "../data.ts";
import { HttpError, applyTemplate, createTemplateParts, field, find, isObj, newVersion, parseSend, readJson, renderForSend, storeFor, updateTemplateParts, variablesMap, versionNumber } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/templates$/, (_m, req) => [200, { data: storeFor(req).templates.map(templateSummary) }]],
  ["POST", /^\/v1\/templates$/, async (_m, req) => {
    const s = storeFor(req);
    const parts = createTemplateParts(await readJson(req));
    if (s.templates.some((t) => t.name === parts.name)) throw new HttpError(409, "template_exists", "A template with that name already exists in this project.");
    const t: TemplateRecord = { id: newId("tp_"), name: parts.name, created_at: iso(Date.now()), versions: [newVersion(parts, 1)] };
    s.templates.unshift(t);
    return [201, templateOut(t)];
  }],
  ["GET", /^\/v1\/templates\/([\w-]+)$/, ([, id = ""], req) => [200, templateOut(find(storeFor(req).templates, id, "template"))]],
  ["PATCH", /^\/v1\/templates\/([\w-]+)$/, async ([, id = ""], req) => {
    const t = find(storeFor(req).templates, id, "template");
    const cur = templateVersion(t, 0);
    if (!cur) throw new HttpError(404, "not_found", "There is no template with that id in this project.");
    t.versions.unshift(newVersion(updateTemplateParts(await readJson(req), cur), cur.version + 1));
    return [200, templateOut(t)];
  }],
  ["DELETE", /^\/v1\/templates\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.templates, id, "template");
    s.templates = s.templates.filter((t) => t.id !== id);
    return [204, "", "text/plain"];
  }],
  ["GET", /^\/v1\/templates\/([\w-]+)\/versions$/, ([, id = ""], req) => {
    const t = find(storeFor(req).templates, id, "template");
    return [200, { data: t.versions.map((v) => ({ version: v.version, subject: v.subject, format: v.format, html: v.html, text: v.text, blocks: v.blocks, variables: v.variables, created_at: v.created_at })) }];
  }],
  ["POST", /^\/v1\/templates\/([\w-]+)\/preview$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    const vars = variablesMap(isObj(body) ? field(body, "variables") : undefined);
    const r = renderForSend(s, id, versionNumber(body), vars);
    return [200, { subject: r.subject, html: r.html, text: r.text, variables: r.variables }];
  }],
  ["POST", /^\/v1\/templates\/([\w-]+)\/test-send$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid test-send JSON.");
    const candidate = {
      template_id: id,
      template_version: versionNumber(body),
      from: field(body, "from"),
      to: field(body, "to"),
      cc: field(body, "cc"),
      bcc: field(body, "bcc"),
      reply_to: field(body, "reply_to"),
      headers: field(body, "headers"),
      tags: field(body, "tags"),
      variables: field(body, "variables"),
    };
    const parsed = parseSend(candidate);
    applyTemplate(s, parsed);
    const auth = req.headers["authorization"];
    const mode: S["Mode"] = typeof auth === "string" && auth.startsWith("Bearer hk_test_") ? "test" : "live";
    const e = addEmail(s, parsed, mode);
    return [202, { id: e.id, status: e.status, mode: e.mode } satisfies S["SendEmailResponse"]];
  }],
];
