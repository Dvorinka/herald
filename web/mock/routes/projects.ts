import type { Route, S } from "../shared.ts";
import { addProject, newId, projectRecord, removeProject, stores } from "../data.ts";
import { HttpError, assertProjectAdmin, canAdminProject, field, isObj, personalExtraProjects, personalProjectFor, readJson, requireCurrentProjectAdmin } from "../shared.ts";

export const routes: Route[] = [
  ["GET", /^\/v1\/projects$/, (_m, req) => {
    requireCurrentProjectAdmin(req);
    return [200, { data: [...stores.values()].filter((s) => canAdminProject(req, s.project.slug)).map(projectRecord) }];
  }],
  ["POST", /^\/v1\/projects$/, async (_m, req) => {
    requireCurrentProjectAdmin(req);
    const body = await readJson(req);
    if (!isObj(body)) throw new HttpError(400, "invalid_json", "The request body is not valid project JSON.");
    const slug = field(body, "slug");
    const name = field(body, "name");
    const scopes = field(body, "scopes");
    const validScopes = Array.isArray(scopes) && scopes.length > 0 && scopes.every((x) => ["send", "read", "inbound", "admin", "emails:read", "emails:send", "emails:admin", "domains:read", "domains:write", "providers:read", "providers:admin", "webhooks:read", "webhooks:write", "inbound:read", "inbound:write", "inbound:admin", "contacts:read", "contacts:write", "suppressions:read", "suppressions:write", "templates:read", "templates:write", "templates:send", "events:read", "events:send", "triggers:read", "triggers:write", "broadcasts:read", "broadcasts:write", "stats:read", "search:read", "dmarc:read", "tlsrpt:read", "instance:read", "audit:admin", "settings:admin", "projects:admin", "members:admin", "apikeys:admin", "sms:read", "sms:send", "sms:admin", "push:read", "push:send", "push:write", "verifications:read", "verifications:write", "voice:read", "voice:send", "voice:admin"].includes(String(x)));
    if (scopes !== undefined && !validScopes) throw new HttpError(400, "invalid_request", "scopes must contain at least one valid scope.");
    if (typeof slug !== "string" || !/^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(slug) || typeof name !== "string" || name.trim() === "" || [...name].length > 120) {
      throw new HttpError(400, "invalid_request", "slug must be lowercase letters, digits and hyphens, and name is required.");
    }
    if (stores.has(slug)) throw new HttpError(409, "already_exists", "A project with that slug already exists.");
    const personal = personalProjectFor(req);
    const s = addProject(slug, name.trim(), { member: personal === undefined });
    if (personal) {
      const extra = personalExtraProjects.get(personal.project.slug) ?? new Set<string>();
      extra.add(slug);
      personalExtraProjects.set(personal.project.slug, extra);
    }
    const plain = `hk_live_${newId("")}`;
    const apiKey: S["CreateApiKeyResponse"] = {
      id: newId("key_"),
      name: "First key",
      prefix: plain.slice(0, 12),
      mode: "live",
      // SAFETY: validScopes checked every entry is a scope enum string.
      scopes: validScopes ? (scopes as S["CreateApiKeyResponse"]["scopes"]) : ["admin"],
      created_at: s.created_at,
      last_used_at: null,
      revoked_at: null,
      key: plain,
    };
    return [201, { project: projectRecord(s), api_key: apiKey }];
  }],
  ["DELETE", /^\/v1\/projects\/([\w-]+)$/, ([, slug = ""], req) => {
    const current = requireCurrentProjectAdmin(req).project.slug;
    if (!stores.has(slug)) throw new HttpError(404, "not_found", "There is no project with that slug.");
    assertProjectAdmin(req, slug);
    if (slug === current) throw new HttpError(400, "cannot_delete_current_project", "Switch to another project before deleting this one.");
    if (stores.size <= 1) throw new HttpError(400, "cannot_delete_last_project", "The instance's last project cannot be deleted.");
    removeProject(slug);
    return [204, "", "text/plain"];
  }],
];
