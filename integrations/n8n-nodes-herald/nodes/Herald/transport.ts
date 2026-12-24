export interface HeraldCredentials {
  baseUrl?: string;
  apiKey?: string;
  project?: string;
  webhookSecret?: string;
}

export interface FetchResponseLike {
  ok: boolean;
  status: number;
  text(): Promise<string>;
}

export type FetchLike = (
  url: string,
  init?: { method?: string; headers?: Record<string, string>; body?: string },
) => Promise<FetchResponseLike>;

export class HeraldApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'HeraldApiError';
    this.status = status;
    this.code = code;
  }
}

function credentialString(value: unknown): string {
  return typeof value === 'string' ? value.trim() : '';
}

/** Build the authenticated Herald `/v1` request headers, omitting empties. */
export function heraldHeaders(
  credentials: HeraldCredentials,
  idempotencyKey?: string,
  hasBody?: boolean,
): Record<string, string> {
  const apiKey = credentialString(credentials.apiKey);
  if (!apiKey) throw new Error('Herald API key is required');
  const headers: Record<string, string> = {
    Authorization: `Bearer ${apiKey}`,
    Accept: 'application/json',
  };
  const project = credentialString(credentials.project);
  if (project) headers['Herald-Project'] = project;
  const key = credentialString(idempotencyKey);
  if (key) headers['Idempotency-Key'] = key;
  if (hasBody) headers['Content-Type'] = 'application/json';
  return headers;
}

/** Call a Herald `/v1` endpoint. Non-2xx responses become HeraldApiError. */
export async function heraldRequest(
  credentials: HeraldCredentials,
  method: 'GET' | 'POST' | 'PATCH' | 'DELETE',
  path: string,
  body?: unknown,
  idempotencyKey?: string,
  fetchImpl: FetchLike = globalThis.fetch as unknown as FetchLike,
): Promise<Record<string, unknown>> {
  const base = credentialString(credentials.baseUrl).replace(/\/+$/, '');
  if (!base) throw new Error('Herald base URL is required');
  if (!path.startsWith('/')) throw new Error(`Herald path must start with /: ${path}`);
  const hasBody = body !== undefined;
  const headers = heraldHeaders(credentials, idempotencyKey, hasBody);
  const response = await fetchImpl(`${base}${path}`, {
    method,
    headers,
    ...(hasBody ? { body: JSON.stringify(body) } : {}),
  });
  const text = await response.text();
  let parsed: unknown;
  if (text.trim()) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = undefined;
    }
  }
  if (!response.ok) {
    const envelope =
      parsed && typeof parsed === 'object' && 'error' in parsed
        ? (parsed as { error?: { code?: unknown; message?: unknown } }).error
        : undefined;
    const code = typeof envelope?.code === 'string' ? envelope.code : 'http_error';
    const message =
      typeof envelope?.message === 'string' && envelope.message
        ? envelope.message
        : `Herald API returned HTTP ${response.status}`;
    throw new HeraldApiError(response.status, code, message);
  }
  if (parsed === undefined || parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return parsed === undefined ? {} : { data: parsed };
  }
  return parsed as Record<string, unknown>;
}

/** Split a comma/semicolon separated address or value list. */
export function parseList(value: unknown): string[] {
  if (Array.isArray(value)) {
    return value
      .map((entry) => (typeof entry === 'string' ? entry.trim() : ''))
      .filter(Boolean);
  }
  if (typeof value !== 'string') return [];
  return value
    .split(/[,;\n]+/)
    .map((entry) => entry.trim())
    .filter(Boolean);
}

/** Parse a JSON object parameter for optional `metadata` or `variables`. */
export function parseObjectParameter(value: unknown): Record<string, unknown> | undefined {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as Record<string, unknown>;
  }
  if (typeof value !== 'string' || !value.trim()) return undefined;
  const parsed: unknown = JSON.parse(value);
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('Expected a JSON object');
  }
  return parsed as Record<string, unknown>;
}

export interface EmailInput {
  from: string;
  to: string[];
  subject?: string;
  html?: string;
  text?: string;
  reply_to?: string;
  cc?: string[];
  bcc?: string[];
  tags?: Array<{ name: string; value: string }>;
  template_id?: string;
  variables?: Record<string, unknown>;
}

/** Build a Herald SendEmailRequest, omitting empty optional fields. */
export function buildEmailBody(input: EmailInput): Record<string, unknown> {
  const body: Record<string, unknown> = {
    from: input.from.trim(),
    to: input.to,
  };
  if (!body.from) throw new Error('From is required');
  if (input.to.length === 0) throw new Error('At least one recipient is required');
  if (input.subject?.trim()) body.subject = input.subject.trim();
  if (input.html?.trim()) body.html = input.html;
  if (input.text?.trim()) body.text = input.text;
  if (input.reply_to?.trim()) body.reply_to = input.reply_to.trim();
  if (input.cc && input.cc.length > 0) body.cc = input.cc;
  if (input.bcc && input.bcc.length > 0) body.bcc = input.bcc;
  if (input.tags && input.tags.length > 0) body.tags = input.tags;
  if (input.template_id?.trim()) body.template_id = input.template_id.trim();
  if (input.variables && Object.keys(input.variables).length > 0) body.variables = input.variables;
  return body;
}

/** Build a Herald SendSMSRequest, omitting empty optional fields. */
export function buildSmsBody(input: {
  to: string;
  body: string;
  sender_id?: string;
  idempotency_key?: string;
  metadata?: Record<string, unknown>;
}): Record<string, unknown> {
  const to = input.to.trim();
  const body = input.body;
  if (!to) throw new Error('To is required');
  if (!body) throw new Error('Message body is required');
  const out: Record<string, unknown> = { to, body };
  if (input.sender_id?.trim()) out.sender_id = input.sender_id.trim();
  if (input.idempotency_key?.trim()) out.idempotency_key = input.idempotency_key.trim();
  if (input.metadata && Object.keys(input.metadata).length > 0) out.metadata = input.metadata;
  return out;
}

/** Build a Herald SendPushRequest, omitting empty optional fields. */
export function buildPushBody(input: {
  subscription_id: string;
  title: string;
  body: string;
  url?: string;
  sender_id?: string;
  idempotency_key?: string;
  metadata?: Record<string, unknown>;
}): Record<string, unknown> {
  const subscription_id = input.subscription_id.trim();
  if (!subscription_id) throw new Error('Subscription ID is required');
  if (!input.title.trim()) throw new Error('Title is required');
  if (!input.body.trim()) throw new Error('Body is required');
  const out: Record<string, unknown> = {
    subscription_id,
    title: input.title,
    body: input.body,
  };
  if (input.url?.trim()) out.url = input.url.trim();
  if (input.sender_id?.trim()) out.sender_id = input.sender_id.trim();
  if (input.idempotency_key?.trim()) out.idempotency_key = input.idempotency_key.trim();
  if (input.metadata && Object.keys(input.metadata).length > 0) out.metadata = input.metadata;
  return out;
}
