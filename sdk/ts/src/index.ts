// @herald/sdk — TypeScript client for herald. Types are generated from
// api/openapi.yaml (src/schema.d.ts, see `just sdk-generate`); the client
// below is a thin fetch wrapper over those operations.
import type { components } from "./schema.js";

export type { components };
export type SendEmailRequest = components["schemas"]["SendEmailRequest"];
export type SendEmailResponse = components["schemas"]["SendEmailResponse"];
export type Email = components["schemas"]["Email"];
export type EmailSummary = components["schemas"]["EmailSummary"];
export type Event = components["schemas"]["Event"];
export type Me = components["schemas"]["Me"];
export type InstanceHealth = components["schemas"]["InstanceHealth"];

export class HeraldError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public requestId?: string,
  ) {
    super(message);
    this.name = "HeraldError";
  }
}

export interface HeraldOptions {
  baseURL: string;
  apiKey: string;
  fetch?: typeof fetch;
}

export class Herald {
  readonly #base: string;
  readonly #key: string;
  readonly #fetch: typeof fetch;

  constructor(opts: HeraldOptions) {
    this.#base = opts.baseURL.replace(/\/$/, "");
    this.#key = opts.apiKey;
    this.#fetch = opts.fetch ?? fetch;
  }

  async #req<T>(path: string, init: RequestInit = {}): Promise<T> {
    const res = await this.#fetch(`${this.#base}${path}`, {
      ...init,
      headers: {
        authorization: `Bearer ${this.#key}`,
        "content-type": "application/json",
        ...(init.headers as Record<string, string> | undefined),
      },
    });
    const body = (await res.json().catch(() => ({}))) as {
      error?: { code?: string; message?: string; request_id?: string };
    } & T;
    if (!res.ok) {
      throw new HeraldError(
        res.status,
        body.error?.code ?? "unknown",
        body.error?.message ?? res.statusText,
        body.error?.request_id,
      );
    }
    return body;
  }

  /** Queue an email. Pass idempotencyKey to honor Idempotency-Key on POST /v1/emails. */
  sendEmail(req: SendEmailRequest, opts?: { idempotencyKey?: string }) {
    return this.#req<SendEmailResponse>("/v1/emails", {
      method: "POST",
      body: JSON.stringify(req),
      headers: opts?.idempotencyKey
        ? { "idempotency-key": opts.idempotencyKey }
        : undefined,
    });
  }

  getEmail(id: string) {
    return this.#req<Email>(`/v1/emails/${encodeURIComponent(id)}`);
  }

  listEmails(params?: Record<string, string>) {
    const q = params ? `?${new URLSearchParams(params)}` : "";
    return this.#req<{ data: EmailSummary[] }>(`/v1/emails${q}`);
  }

  listEvents(params?: Record<string, string>) {
    const q = params ? `?${new URLSearchParams(params)}` : "";
    return this.#req<{ data: Event[] }>(`/v1/events${q}`);
  }

  getMe() {
    return this.#req<Me>("/v1/me");
  }

  getInstanceHealth() {
    return this.#req<InstanceHealth>("/v1/instance/health");
  }
}
