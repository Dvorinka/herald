import { ApiError } from "@/api/client";

/** Where a failed /v1/me sends the browser: first-run bootstrap or login. */
export function authGate(error: unknown): "bootstrap" | "login" | null {
  if (!(error instanceof ApiError)) return null;
  if (error.code === "bootstrap_required") return "bootstrap";
  if (error.code === "unauthorized") return "login";
  return null;
}

/** A post-auth destination from ?next=, kept same-origin and off the auth pages themselves. */
export function safeNext(raw: string | null | undefined): string {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//") || raw.startsWith("/\\")) return "/";
  const path = raw.split("?")[0];
  if (path === "/login" || path === "/bootstrap") return "/";
  return raw;
}
