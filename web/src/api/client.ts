import createClient from "openapi-fetch";

import type { components, paths } from "./schema";

export type Schemas = components["schemas"];

/** An API error with the server's `code`, so screens can say what happened. */
export class ApiError extends Error {
  readonly code: string;
  readonly status: number;
  readonly requestId: string | undefined;
  constructor(status: number, code: string, message: string, requestId?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.requestId = requestId;
  }
}

// Same origin: the Go server serves the dashboard and /v1. In dev, Vite answers
// /v1 from the mock (web/mock) or proxies it to HERALD_API_URL.
export const api = createClient<paths>({ baseUrl: "", credentials: "include" });

/** The herald_csrf cookie's value: the double-submit token for session calls. */
export function csrfToken(): string | undefined {
  if (typeof document === "undefined") return undefined;
  for (const part of document.cookie.split(";")) {
    const [name, ...rest] = part.trim().split("=");
    if (name === "herald_csrf") return decodeURIComponent(rest.join("="));
  }
  return undefined;
}

// Session mutations must echo the herald_csrf cookie as X-Herald-CSRF (the
// contract's double-submit rule); API-key calls never carry the header
// because the cookie is absent outside a dashboard session.
api.use({
  onRequest({ request }) {
    if (request.method !== "GET" && request.method !== "HEAD" && request.method !== "OPTIONS") {
      const csrf = csrfToken();
      if (csrf) request.headers.set("X-Herald-CSRF", csrf);
    }

    return request;
  },
});

function isErrorBody<E>(v: E): v is E & Schemas["Error"] {
  if (typeof v !== "object" || v === null || !("error" in v)) return false;
  const e = v.error;
  return typeof e === "object" && e !== null && "code" in e && "message" in e;
}

/** Returns `data` or throws an ApiError built from the response. */
export async function unwrap<T, E>(
  call: Promise<{ data?: T; error?: E; response: Response }>,
): Promise<T> {
  let res: Awaited<typeof call>;
  try {
    res = await call;
  } catch (e) {
    throw new ApiError(0, "network_error", e instanceof Error ? e.message : "The request did not reach herald.");
  }
  const { data, error, response } = res;
  if (response.status === 204 && error === undefined && data === undefined) {
    // SAFETY: openapi-fetch represents a successful no-content response as undefined; 204 callers use void.
    return undefined as T;
  }
  if (error !== undefined || data === undefined) {
    const rid = response.headers.get("x-request-id") ?? undefined;
    if (isErrorBody(error)) {
      throw new ApiError(response.status, error.error.code, error.error.message, error.error.request_id ?? rid);
    }
    throw new ApiError(response.status, `http_${response.status}`, response.statusText || "Request failed", rid);
  }
  return data;
}

/** The header that scopes a call to the project in the URL. */
export const scoped = (project: string) => ({ "Herald-Project": project });
