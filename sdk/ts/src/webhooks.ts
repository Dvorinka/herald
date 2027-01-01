// Standard Webhooks verification using WebCrypto (Node 20+, Edge, browsers).
// Signed content is "{msgID}.{timestamp}.{body}"; the signature header holds
// one or more "v1,<base64 HMAC-SHA256>" entries (rotation grace window).

function decodeBase64(b64: string): Uint8Array<ArrayBuffer> {
  const padded = b64 + "=".repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function keyBytes(secret: string): Uint8Array<ArrayBuffer> {
  if (!secret) throw new Error("herald: empty webhook secret");
  if (secret.startsWith("whsec_")) {
    const encoded = secret.slice("whsec_".length);
    if (!encoded) throw new Error("herald: empty webhook secret");
    const key = decodeBase64(encoded);
    if (key.length === 0) throw new Error("herald: empty webhook secret");
    return key;
  }
  return new TextEncoder().encode(secret);
}

export async function verifyWebhookSignature(
  secret: string,
  msgID: string,
  timestamp: string,
  body: string | Uint8Array,
  signatureHeader: string,
  toleranceSeconds = 300,
): Promise<void> {
  const ts = Number(timestamp);
  if (!Number.isFinite(ts)) throw new Error(`herald: invalid webhook timestamp ${timestamp}`);
  const tol = toleranceSeconds > 0 ? toleranceSeconds : 300;
  if (Math.abs(Date.now() / 1000 - ts) > tol) {
    throw new Error("herald: webhook timestamp outside tolerance");
  }
  const keyRaw = keyBytes(secret);
  const key = await crypto.subtle.importKey("raw", keyRaw, { name: "HMAC", hash: "SHA-256" }, false, ["verify"]);
  const bodyBytes = typeof body === "string" ? new TextEncoder().encode(body) : (body as Uint8Array<ArrayBuffer>);
  const prefix = new TextEncoder().encode(`${msgID}.${timestamp}.`);
  const signed = new Uint8Array(prefix.length + bodyBytes.length);
  signed.set(prefix);
  signed.set(bodyBytes, prefix.length);
  // Bound signature attempts: a hostile header with thousands of entries
  // must not multiply one body-sized HMAC verification per entry.
  if (signatureHeader.length > 16_384) throw new Error("herald: webhook signature header too large");
  let attempts = 0;
  for (const part of signatureHeader.split(/\s+/)) {
    if (!part || !part.startsWith("v1,")) continue;
    if (++attempts > 16) break;
    let sig: Uint8Array<ArrayBuffer>;
    try {
      sig = decodeBase64(part.slice(3));
    } catch {
      continue;
    }
    if (sig.length !== 32) continue;
    if (await crypto.subtle.verify("HMAC", key, sig, signed)) return;
  }
  throw new Error("herald: webhook signature mismatch");
}

export const WEBHOOK_PQ_PUBLIC_KEY_PREFIX = "hmldsa65pk_";
export const WEBHOOK_PQ_CONTEXT = "herald-webhook-v1";
const MLDSA65_PUBLIC_KEY_LEN = 1952;
const MLDSA65_SIGNATURE_LEN = 3309;
// 22-byte ASN.1 SubjectPublicKeyInfo prefix for FIPS 204 ML-DSA-65 (OID 2.16.840.1.101.3.4.3.18).
const MLDSA65_SPKI_PREFIX = Uint8Array.from([
  0x30, 0x82, 0x07, 0xb2, 0x30, 0x0b, 0x06, 0x09, 0x60, 0x86, 0x48,
  0x01, 0x65, 0x03, 0x04, 0x03, 0x12, 0x03, 0x82, 0x07, 0xa1, 0x00,
]);

function decodeBase64Url(b64url: string): Uint8Array<ArrayBuffer> {
  return decodeBase64(b64url.replace(/-/g, "+").replace(/_/g, "/"));
}

async function sha256HexPrefix8(data: Uint8Array<ArrayBuffer>): Promise<string> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", data));
  return Array.from(digest.slice(0, 8), (b) => b.toString(16).padStart(2, "0")).join("");
}

export async function parseWebhookPQPublicKey(
  encoded: string,
): Promise<{ raw: Uint8Array<ArrayBuffer>; keyId: string; spkiDer: Uint8Array<ArrayBuffer> }> {
  const trimmed = encoded.trim();
  if (!trimmed.startsWith(WEBHOOK_PQ_PUBLIC_KEY_PREFIX)) {
    throw new Error(`herald: ML-DSA-65 public key must start with ${WEBHOOK_PQ_PUBLIC_KEY_PREFIX}`);
  }
  const b64 = trimmed.slice(WEBHOOK_PQ_PUBLIC_KEY_PREFIX.length);
  if (!b64) throw new Error("herald: empty ML-DSA-65 public key");
  const raw = decodeBase64Url(b64);
  if (raw.length !== MLDSA65_PUBLIC_KEY_LEN) {
    throw new Error(`herald: invalid ML-DSA-65 public key length ${raw.length}`);
  }
  const spkiDer = new Uint8Array(MLDSA65_SPKI_PREFIX.length + raw.length);
  spkiDer.set(MLDSA65_SPKI_PREFIX);
  spkiDer.set(raw, MLDSA65_SPKI_PREFIX.length);
  const keyId = await sha256HexPrefix8(raw);
  return { raw, keyId, spkiDer };
}

export type WebhookPQVerifier = (
  pubBytes: Uint8Array,
  signed: Uint8Array,
  signature: Uint8Array,
  context: Uint8Array,
) => boolean | Promise<boolean>;

type NodeCryptoLike = {
  createPublicKey: (input: { key: Uint8Array; format: "der"; type: "spki" }) => unknown;
  verify: (algorithm: null, data: Uint8Array, key: { key: unknown; context: Uint8Array }, signature: Uint8Array) => boolean;
};

async function verifyMLDSA65Node(
  spkiDer: Uint8Array,
  signed: Uint8Array,
  sig: Uint8Array,
  context: Uint8Array,
): Promise<boolean> {
  // Keep @herald/sdk free of @types/node so browser/Edge builds typecheck cleanly.
  const specifier = "node:crypto";
  const nodeCrypto = (await import(/* @vite-ignore */ specifier)) as NodeCryptoLike;
  const key = nodeCrypto.createPublicKey({ key: spkiDer, format: "der", type: "spki" });
  return nodeCrypto.verify(null, signed, { key, context }, sig);
}

export async function verifyWebhookPQSignature(
  publicKey: string,
  msgID: string,
  timestamp: string,
  body: string | Uint8Array,
  pqSignatureHeader: string,
  options?: {
    toleranceSeconds?: number;
    keyIdHeader?: string;
    verifier?: WebhookPQVerifier;
  },
): Promise<void> {
  const { raw, keyId, spkiDer } = await parseWebhookPQPublicKey(publicKey);
  if (options?.keyIdHeader && options.keyIdHeader.trim() && options.keyIdHeader.trim() !== keyId) {
    throw new Error("herald: webhook PQ key id mismatch");
  }
  const ts = Number(timestamp);
  if (!Number.isFinite(ts)) throw new Error(`herald: invalid webhook timestamp ${timestamp}`);
  const tol = options?.toleranceSeconds && options.toleranceSeconds > 0 ? options.toleranceSeconds : 300;
  if (Math.abs(Date.now() / 1000 - ts) > tol) {
    throw new Error("herald: webhook timestamp outside tolerance");
  }
  if (!pqSignatureHeader || pqSignatureHeader.length > 65_536) {
    throw new Error("herald: missing or oversized webhook-signature-pq header");
  }
  const bodyBytes = typeof body === "string" ? new TextEncoder().encode(body) : (body as Uint8Array<ArrayBuffer>);
  const prefix = new TextEncoder().encode(`${msgID}.${timestamp}.`);
  const signed = new Uint8Array(prefix.length + bodyBytes.length);
  signed.set(prefix);
  signed.set(bodyBytes, prefix.length);
  const ctx = new TextEncoder().encode(WEBHOOK_PQ_CONTEXT);
  let attempts = 0;
  for (const part of pqSignatureHeader.split(/\s+/)) {
    if (!part || !part.startsWith("mldsa65,")) continue;
    if (++attempts > 8) break;
    let sig: Uint8Array<ArrayBuffer>;
    try {
      sig = decodeBase64(part.slice("mldsa65,".length));
    } catch {
      continue;
    }
    if (sig.length !== MLDSA65_SIGNATURE_LEN) continue;
    const ok = options?.verifier
      ? await options.verifier(raw, signed, sig, ctx)
      : await verifyMLDSA65Node(spkiDer, signed, sig, ctx);
    if (ok) return;
  }
  throw new Error("herald: webhook PQ signature mismatch");
}

export async function verifyWebhookDualSignature(
  secret: string,
  publicKey: string,
  msgID: string,
  timestamp: string,
  body: string | Uint8Array,
  signatureHeader: string,
  pqSignatureHeader: string,
  options?: {
    toleranceSeconds?: number;
    keyIdHeader?: string;
    verifier?: WebhookPQVerifier;
  },
): Promise<void> {
  await verifyWebhookSignature(secret, msgID, timestamp, body, signatureHeader, options?.toleranceSeconds ?? 300);
  await verifyWebhookPQSignature(publicKey, msgID, timestamp, body, pqSignatureHeader, options);
}
