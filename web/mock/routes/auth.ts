import type { Route, S } from "../shared.ts";
import { me } from "../data.ts";
import { EMAIL_RE, HttpError, MOCK_CURRENT_SESSION, MOCK_RECOVERY_CODES, MOCK_TOTP_CODE, MOCK_TOTP_SECRET, authMe, cookieValue, ensurePersonalProject, field, isObj, mockCsrfOK, mockRequireSignedIn, mockSessions, mockTotpAccount, mockTotpCodeOK, mockTotpEnabled, mockTotpStateHeaders, personalCookie, preferencesUpdate, prefsFor, projectsForSession, readJson, sessionHeaders } from "../shared.ts";

export const routes: Route[] = [
  // Dev-mock auth state rides in a cookie so parallel e2e workers stay isolated:
  // herald_mock_state=bootstrap|out gates /v1/me; absent means signed in (the
  // fixture default every pre-auth screen test relies on).
  ["GET", /^\/v1\/me$/, (_m, req) => {
    const state = cookieValue(req, "herald_mock_state");
    if (state === "bootstrap") throw new HttpError(401, "bootstrap_required", "This instance has no users yet; create the first account.");
    if (state === "out" || state === "totpout") throw new HttpError(401, "unauthorized", "Sign in to continue.");
    if (state === "totp") return [200, { ...me, user: { ...me.user, totp_enabled: true } }];
    // A signed-in account is never tenantless: the first read provisions its
    // personal project, like the server, and the session carries it onwards.
    if (state === "no-projects") {
      const personal = ensurePersonalProject(me.user.name);
      return [200, { ...me, projects: [personal.project] }, undefined, {
        "set-cookie": [personalCookie(personal.project.slug), "herald_mock_state=; Path=/; Max-Age=0"],
      }];
    }
    return [200, { ...me, projects: projectsForSession(req) }];
  }],
  ["POST", /^\/v1\/auth\/bootstrap$/, async (_m, req) => {
    // Mirrors the server's optional bootstrap token: only when the fixture
    // configures one (herald_mock_bootstrap_token cookie) must the
    // X-Herald-Bootstrap-Token header match it; blank always passes here.
    const requiredBootstrapToken = cookieValue(req, "herald_mock_bootstrap_token");
    if (requiredBootstrapToken && req.headers["x-herald-bootstrap-token"] !== requiredBootstrapToken) {
      throw new HttpError(403, "invalid_bootstrap_token", "Send the bootstrap token in the X-Herald-Bootstrap-Token header.");
    }
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const rawName = field(v, "name");
    const rawEmail = field(v, "email");
    const rawPassword = field(v, "password");
    const name = typeof rawName === "string" ? rawName.trim() : "";
    const email = typeof rawEmail === "string" ? rawEmail.trim().toLowerCase() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (name === "" || [...name].length > 120 || !EMAIL_RE.test(email) || [...password].length < 12 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "name, a valid email and a password of 12 to 1024 characters are required.");
    }
    // The upgrade-guard admin key (Authorization header) is not checked by the mock.
    const personal = ensurePersonalProject(name);
    const headers = sessionHeaders();
    headers["set-cookie"].push(personalCookie(personal.project.slug));
    return [201, { user: { id: "usr_7Hq2", name, email, created_at: "2026-05-20T12:00:00Z", totp_enabled: false }, projects: [personal.project] } satisfies S["Me"], undefined, headers] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/auth\/login$/, async (_m, req) => {
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const rawEmail = field(v, "email");
    const rawPassword = field(v, "password");
    const email = typeof rawEmail === "string" ? rawEmail.trim().toLowerCase() : "";
    const password = typeof rawPassword === "string" ? rawPassword : "";
    if (!EMAIL_RE.test(email) || password.length < 1 || [...password].length > 1024) {
      throw new HttpError(400, "invalid_request", "A valid email and password are required.");
    }
    // Mock fixture: this password always fails, so screens can show the error.
    if (password === "wrong-password") throw new HttpError(401, "invalid_credentials", "That email or password is not right.");
    // With herald_mock_state=totpout the fixture account has TOTP on: login then
    // needs the mock code or a mock recovery code, like the real server.
    if (mockTotpAccount(req)) {
      const code = field(v, "totp_code");
      if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(401, "invalid_credentials", "That email or password is not right.");
      return [200, authMe({ ...me.user, email, totp_enabled: true }, req), undefined, mockTotpStateHeaders(true)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
    }
    return [200, authMe({ ...me.user, email }, req), undefined, sessionHeaders()] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  // SSO mirrors the server's shape: config answers enabled only under the
  // herald_mock_oidc=1 fixture cookie (disabled by default, like an
  // unconfigured instance); login/callback 404 while disabled, and once
  // enabled they land on the dashboard with session cookies — the mock
  // skips the issuer round-trip, so e2e exercises button presence and the
  // landing, not the OAuth exchange (the Go suite covers that).
  ["GET", /^\/v1\/auth\/oidc\/config$/, (_m, req) => {
    return [200, { enabled: cookieValue(req, "herald_mock_oidc") === "1" } satisfies S["OIDCConfig"]];
  }],
  ["GET", /^\/v1\/auth\/oidc\/login$/, (_m, req) => {
    if (cookieValue(req, "herald_mock_oidc") !== "1") throw new HttpError(404, "not_found", "SSO is not configured on this instance.");
    return [302, null, undefined, { location: "/", ...sessionHeaders() }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["GET", /^\/v1\/auth\/oidc\/callback$/, (_m, req) => {
    if (cookieValue(req, "herald_mock_oidc") !== "1") throw new HttpError(404, "not_found", "SSO is not configured on this instance.");
    return [302, null, undefined, { location: "/", ...sessionHeaders() }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/auth\/logout$/, (_m, req) => {
    // Mirrors the server's double-submit check: the header must echo the cookie.
    if (!req.headers["x-herald-csrf"] || req.headers["x-herald-csrf"] !== cookieValue(req, "herald_csrf")) {
      throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    }
    return [204, null, undefined, {
      "set-cookie": [
        "herald_session=; Path=/; Max-Age=0; HttpOnly",
        "herald_csrf=; Path=/; Max-Age=0",
        "herald_mock_state=out; Path=/; SameSite=Lax",
      ],
    }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/me\/totp$/, (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (mockTotpEnabled(req)) throw new HttpError(409, "totp_enabled", "Authenticator sign-in is already on for this account.");
    return [200, { secret: MOCK_TOTP_SECRET, otpauth_url: `otpauth://totp/herald:${me.user.email}?secret=${MOCK_TOTP_SECRET}&issuer=herald&digits=6&period=30` }];
  }],
  ["POST", /^\/v1\/me\/totp\/confirm$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (mockTotpEnabled(req)) throw new HttpError(409, "totp_enabled", "Authenticator sign-in is already on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (code !== MOCK_TOTP_CODE) throw new HttpError(400, "invalid_totp_code", "That code is not right. Check the time on your authenticator app and try again.");
    return [200, { recovery_codes: [...MOCK_RECOVERY_CODES] }, undefined, mockTotpStateHeaders(true)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["POST", /^\/v1\/me\/totp\/recovery-codes$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (!mockTotpEnabled(req)) throw new HttpError(409, "totp_not_enabled", "Authenticator sign-in is not on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(400, "invalid_totp_code", "That code is not right.");
    return [200, { recovery_codes: [...MOCK_RECOVERY_CODES] }];
  }],
  ["DELETE", /^\/v1\/me\/totp$/, async (_m, req) => {
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    if (!mockTotpEnabled(req)) throw new HttpError(409, "totp_not_enabled", "Authenticator sign-in is not on for this account.");
    const v = await readJson(req);
    const code = isObj(v) ? field(v, "code") : undefined;
    if (typeof code !== "string" || !mockTotpCodeOK(code)) throw new HttpError(400, "invalid_totp_code", "That code is not right.");
    return [204, null, undefined, mockTotpStateHeaders(false)] satisfies [number, unknown, string?, Record<string, string | string[]>?];
  }],
  ["GET", /^\/v1\/me\/sessions$/, (_m, req) => {
    mockRequireSignedIn(req);
    return [200, { sessions: [...mockSessions.current] } satisfies S["SessionListResponse"]];
  }],
  ["DELETE", /^\/v1\/me\/sessions\/([^/]+)$/, (m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const id = m[1];
    if (!mockSessions.current.some((s) => s.id === id)) throw new HttpError(404, "not_found", "There is no session with that id for this account.");
    mockSessions.current = mockSessions.current.filter((s) => s.id !== id);
    if (id === MOCK_CURRENT_SESSION) {
      return [204, null, undefined, {
        "set-cookie": [
          "herald_session=; Path=/; Max-Age=0; HttpOnly",
          "herald_csrf=; Path=/; Max-Age=0",
          "herald_mock_state=out; Path=/; SameSite=Lax",
        ],
      }] satisfies [number, unknown, string?, Record<string, string | string[]>?];
    }
    return [204, null];
  }],
  ["POST", /^\/v1\/me\/sessions\/revoke-others$/, (_m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const revoked = mockSessions.current.filter((s) => !s.current).length;
    mockSessions.current = mockSessions.current.filter((s) => s.current);
    return [200, { revoked } satisfies S["RevokeOtherSessionsResponse"]];
  }],
  ["PUT", /^\/v1\/me\/password$/, async (_m, req) => {
    mockRequireSignedIn(req);
    if (!mockCsrfOK(req)) throw new HttpError(403, "invalid_csrf", "Send the herald_csrf cookie's value in the X-Herald-CSRF header.");
    const v = await readJson(req);
    if (!isObj(v)) throw new HttpError(400, "invalid_request", "Expected a JSON object.");
    const current = field(v, "current_password");
    const next = field(v, "new_password");
    if (current !== "correct horse battery") throw new HttpError(401, "invalid_current_password", "That current password is not right.");
    if (typeof next !== "string" || [...next].length < 12 || [...next].length > 1024) throw new HttpError(400, "invalid_request", "The new password must be 12 to 1024 characters.");
    // Like the server, a password change revokes every other session.
    mockSessions.current = mockSessions.current.filter((s) => s.current);
    return [204, null];
  }],
  ["GET", /^\/v1\/me\/preferences$/, (_m, req) => [200, prefsFor(req)]],
  ["PUT", /^\/v1\/me\/preferences$/, async (_m, req) => [200, preferencesUpdate(await readJson(req), prefsFor(req))]],
];
