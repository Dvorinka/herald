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
