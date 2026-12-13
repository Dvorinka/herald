import { ApiError } from "@/api/client";

import { t } from "./i18n";

/** Where a failed /v1/me sends the browser: first-run bootstrap or login. */
export function authGate(error: unknown): "bootstrap" | "login" | null {
  if (!(error instanceof ApiError)) return null;
  if (error.code === "bootstrap_required") return "bootstrap";
  if (error.code === "unauthorized") return "login";
  return null;
}

/** The login page's ?error= from a refused SSO callback: one generic line, mirroring the server's refusal (which never says which check failed). */
export function oidcErrorMessage(raw: string | null | undefined): string | null {
  return raw === "oidc_failed" ? t("SSO sign-in did not complete. Try again, or sign in with your email and password.") : null;
}

/** Where the SSO button sends the browser (a full navigation, not the router): the server's login redirect, carrying the validated ?next=. */
export function ssoStartPath(next: string | null | undefined): string {
  const dest = safeNext(next);
  return dest === "/" ? "/v1/auth/oidc/login" : `/v1/auth/oidc/login?next=${encodeURIComponent(dest)}`;
}

/** A post-auth destination from ?next=, kept same-origin and off the auth pages themselves. */
export function safeNext(raw: string | null | undefined): string {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "/";
  const path = raw.split("?")[0];
  if (path === "/login" || path === "/bootstrap") return "/";
  return raw;
}
