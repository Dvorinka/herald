import type { Route } from "../shared.ts";
import { HttpError, field, isObj, mockCsrfOK, mockRequireSignedIn, readJson } from "../shared.ts";

interface MockGrant {
  id: string;
  client_id: string;
  client_name: string;
  project_id: string;
  project_slug: string;
  project_name: string;
  scopes: string[];
  expires_at: string;
  last_used_at: string | null;
  created_at: string;
}

const mockGrants: MockGrant[] = [
  {
    id: "oat_demo_1",
    client_id: "oac_demo_claude",
    client_name: "Claude Code",
    project_id: "prj_1",
    project_slug: "acme",
    project_name: "Acme",
    scopes: ["read", "domains:read"],
    expires_at: "2027-02-01T00:00:00Z",
    last_used_at: "2027-01-01T12:00:00Z",
    created_at: "2027-01-01T10:00:00Z",
  },
];

export const routes: Route[] = [
  ["GET", /^\/v1\/oauth\/clients\/([^/]+)$/, (m, req) => {
    mockRequireSignedIn(req);
    const id = decodeURIComponent(m[1] ?? "");
    return [200, {
      client_id: id,
      client_name: id.includes("claude") ? "Claude Code" : "MCP Client",
      redirect_uris: ["http://127.0.0.1:4321/callback"],
      grant_types: ["authorization_code", "refresh_token"],
      token_endpoint_auth_method: "none",
      created_at: "2027-01-01T10:00:00Z",
    }];
  }],
  ["POST", /^\/v1\/oauth\/approve$/, async (_m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const redir = String(field(v, "redirect_uri") ?? "http://127.0.0.1:4321/callback");
    const state = typeof field(v, "state") === "string" ? String(field(v, "state")) : "";
    const url = new URL(redir);
    url.searchParams.set("code", "hmoc_mock_code_123");
    if (state) url.searchParams.set("state", state);
    return [200, { redirect_to: url.toString() }];
  }],
  ["GET", /^\/v1\/oauth\/grants$/, (_m, req) => {
    mockRequireSignedIn(req);
    return [200, { data: mockGrants }];
  }],
  ["DELETE", /^\/v1\/oauth\/grants\/([^/]+)$/, (m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const id = decodeURIComponent(m[1] ?? "");
    const idx = mockGrants.findIndex((g) => g.id === id);
    if (idx < 0) throw new HttpError(404, "not_found", "There is no active OAuth grant with that id.");
    mockGrants.splice(idx, 1);
    return [204, null];
  }],
];
