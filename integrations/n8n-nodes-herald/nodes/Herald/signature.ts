import { createHmac, timingSafeEqual } from 'node:crypto';

export interface VerifySignatureInput {
  secret: string;
  id: string | undefined;
  timestamp: string | undefined;
  signature: string | undefined;
  rawBody: string | Buffer;
  toleranceSeconds?: number;
  nowSeconds?: number;
}

export class WebhookSignatureError extends Error {
  constructor(message: string) {
    super(message);
    this.name = 'WebhookSignatureError';
  }
}

/** Decode a Standard Webhooks `whsec_<base64>` secret into HMAC key bytes. */
export function decodeWebhookSecret(secret: string): Buffer {
  const value = secret.trim();
  if (!value) throw new WebhookSignatureError('webhook secret is empty');
  const encoded = value.startsWith('whsec_') ? value.slice('whsec_'.length) : value;
  if (!/^[A-Za-z0-9+/_-]+={0,2}$/.test(encoded)) {
    throw new WebhookSignatureError('webhook secret is not valid base64');
  }
  const key = Buffer.from(encoded, encoded.includes('-') || encoded.includes('_') ? 'base64url' : 'base64');
  if (key.length === 0) throw new WebhookSignatureError('webhook secret decoded to an empty key');
  return key;
}

/** Compute one Standard Webhooks signature header value (`v1,<base64>`). */
export function computeSignature(
  secret: string,
  id: string,
  timestamp: string,
  rawBody: string | Buffer,
): string {
  const key = decodeWebhookSecret(secret);
  const mac = createHmac('sha256', key);
  mac.update(`${id}.${timestamp}.`);
  mac.update(typeof rawBody === 'string' ? Buffer.from(rawBody, 'utf8') : rawBody);
  return `v1,${mac.digest('base64')}`;
}

/**
 * Verify a Herald/Standard Webhooks delivery: HMAC-SHA256 over
 * `${webhook-id}.${webhook-timestamp}.${rawBody}` in base64, with optional
 * rotation grace (space-separated signatures, any matching entry passes).
 */
export function verifyHeraldSignature(input: VerifySignatureInput): void {
  if (!input.secret.trim()) throw new WebhookSignatureError('missing webhook secret');
  if (!input.id) throw new WebhookSignatureError('missing webhook-id header');
  if (!input.timestamp) throw new WebhookSignatureError('missing webhook-timestamp header');
  if (!input.signature) throw new WebhookSignatureError('missing webhook-signature header');
  if (!/^\d+$/.test(input.timestamp)) {
    throw new WebhookSignatureError('webhook-timestamp header is not an integer');
  }
  const timestamp = Number(input.timestamp);
  const now = input.nowSeconds ?? Math.floor(Date.now() / 1000);
  const tolerance = input.toleranceSeconds ?? 300;
  if (tolerance > 0 && Math.abs(now - timestamp) > tolerance) {
    throw new WebhookSignatureError('webhook-timestamp is outside the allowed tolerance');
  }

  const key = decodeWebhookSecret(input.secret);
  const raw = typeof input.rawBody === 'string' ? Buffer.from(input.rawBody, 'utf8') : input.rawBody;
  const mac = createHmac('sha256', key);
  mac.update(`${input.id}.${input.timestamp}.`);
  mac.update(raw);
  const expected = mac.digest();

  let matched = false;
  for (const part of input.signature.split(/\s+/).filter(Boolean)) {
    if (!part.startsWith('v1,')) continue;
    let provided: Buffer;
    try {
      provided = Buffer.from(part.slice(3), 'base64');
    } catch {
      continue;
    }
    if (provided.length === expected.length && timingSafeEqual(provided, expected)) {
      matched = true;
    }
  }
  if (!matched) throw new WebhookSignatureError('webhook signature does not match');
}

/** Read a header case-insensitively from a webhook request header bag. */
export function readHeader(
  headers: Record<string, string | string[] | undefined> | undefined,
  name: string,
): string | undefined {
  if (!headers) return undefined;
  const wanted = name.toLowerCase();
  for (const [key, value] of Object.entries(headers)) {
    if (key.toLowerCase() !== wanted) continue;
    if (Array.isArray(value)) return value[0];
    return value;
  }
  return undefined;
}

/** Extract the exact request body bytes used for signature verification. */
export function extractRawBody(request: {
  rawBody?: string | Buffer;
  body?: unknown;
}): Buffer {
  if (typeof request.rawBody === 'string') return Buffer.from(request.rawBody, 'utf8');
  if (Buffer.isBuffer(request.rawBody)) return request.rawBody;
  if (typeof request.body === 'string') return Buffer.from(request.body, 'utf8');
  if (Buffer.isBuffer(request.body)) return request.body;
  if (request.body === undefined) return Buffer.alloc(0);
  return Buffer.from(JSON.stringify(request.body), 'utf8');
}
