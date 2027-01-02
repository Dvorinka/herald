import type { Route, S } from "../shared.ts";
import { attempt, iso, newId, testDelivery } from "../data.ts";
import { HttpError, endpointFields, endpointOut, find, page, readJson, storeFor, webhookSecret } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/webhook-endpoints$/, (_m, req) => [200, { data: storeFor(req).endpoints.map(endpointOut) }]],
  ["POST", /^\/v1\/webhook-endpoints$/, async (_m, req) => {
    const s = storeFor(req);
    const body = endpointFields(await readJson(req), false);
    const ep: S["WebhookEndpoint"] = {
      id: newId("we_"),
      url: body.url ?? "",
      description: body.description ?? "",
      events: body.events ?? [],
      inbound_include: body.inbound_include ?? [],
      payload_format: body.payload_format ?? "herald",
      custom_header_names: body.custom_headers ? Object.keys(body.custom_headers).toSorted() : [],
      status: "enabled",
      failing_since: null,
      old_secret_expires_at: null,
      disable_at: null,
      waiting: 0,
      created_at: iso(Date.now()),
    };
    s.endpoints.unshift(ep);
    return [201, { ...ep, secret: webhookSecret() }];
  }],
  ["GET", /^\/v1\/webhook-endpoints\/([\w-]+)$/, ([, id = ""], req) => [200, endpointOut(find(storeFor(req).endpoints, id, "webhook endpoint"))]],
  ["PATCH", /^\/v1\/webhook-endpoints\/([\w-]+)$/, async ([, id = ""], req) => {
    const ep = find(storeFor(req).endpoints, id, "webhook endpoint");
    const body = endpointFields(await readJson(req), true);
    if (body.url !== undefined) ep.url = body.url;
    if (body.description !== undefined) ep.description = body.description;
    if (body.events !== undefined) ep.events = body.events;
    if (body.inbound_include !== undefined) ep.inbound_include = body.inbound_include;
    if (body.payload_format !== undefined) ep.payload_format = body.payload_format;
    if (body.custom_headers !== undefined) ep.custom_header_names = Object.keys(body.custom_headers).toSorted();
    return [200, endpointOut(ep)];
  }],
  ["DELETE", /^\/v1\/webhook-endpoints\/([\w-]+)$/, ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    s.endpoints = s.endpoints.filter((e) => e.id !== id);
    return [204, "", "text/plain"];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/rotate-secret$/, ([, id = ""], req) => {
    const ep = find(storeFor(req).endpoints, id, "webhook endpoint");
    ep.old_secret_expires_at = iso(Date.now() + 24 * 60 * 60_000);
    return [200, { ...endpointOut(ep), secret: webhookSecret() }];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/test$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [202, testDelivery(s, find(s.endpoints, id, "webhook endpoint"))];
  }],
  ["GET", /^\/v1\/webhook-endpoints\/([\w-]+)\/deliveries$/, ([, id = ""], req, url) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    return [200, page(s.deliveries.filter((d) => d.endpoint_id === id), url)];
  }],
  ["POST", /^\/v1\/webhook-endpoints\/([\w-]+)\/replay$/, async ([, id = ""], req) => {
    const s = storeFor(req);
    find(s.endpoints, id, "webhook endpoint");
    // SAFETY: readJson returns parsed JSON or {}; every field is validated below before use (status enum, date parse), mirroring the Go handler.
    const body = (await readJson(req).catch(() => ({}))) as S["BulkWebhookReplayRequest"];
    const statuses = ["delivered", "retrying", "failed", "pending"];
    if (body.status !== undefined && !statuses.includes(body.status)) throw new HttpError(400, "invalid_filter", "status must be one of delivered, retrying, failed, pending.");
    const after = body.after ? new Date(body.after).getTime() : null;
    const before = body.before ? new Date(body.before).getTime() : null;
    if ((body.after && Number.isNaN(after)) || (body.before && Number.isNaN(before))) throw new HttpError(400, "invalid_filter", "after and before must be RFC 3339 timestamps.");
    if (after !== null && before !== null && after >= before) throw new HttpError(400, "invalid_filter", "after must be before before.");
    const matched = s.deliveries
      .filter((d) => d.endpoint_id === id)
      .filter((d) => !body.status || d.status === body.status)
      .filter((d) => after === null || new Date(d.created_at).getTime() >= after)
      .filter((d) => before === null || new Date(d.created_at).getTime() < before)
      .toSorted((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id));
    const replayed = body.dry_run ? 0 : Math.min(matched.length, 100);
    for (const d of matched.slice(0, replayed)) {
      d.status = "pending";
      d.next_attempt_at = iso(Date.now());
    }
    return [body.dry_run ? 200 : 202, { matched: matched.length, replayed, truncated: matched.length > 100 }];
  }],
  ["GET", /^\/v1\/webhook-deliveries\/([\w-]+)$/, ([, id = ""], req) => [200, find(storeFor(req).deliveries, id, "delivery")]],
  ["POST", /^\/v1\/webhook-deliveries\/([\w-]+)\/replay$/, ([, id = ""], req) => {
    const s = storeFor(req);
    return [202, attempt(s, find(s.deliveries, id, "delivery"))];
  }],
];
