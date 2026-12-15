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
  if (secret.startsWith("whsec_")) return decodeBase64(secret.slice("whsec_".length));
  if (!secret) throw new Error("herald: empty webhook secret");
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
  for (const part of signatureHeader.split(/\s+/).filter(Boolean)) {
    if (!part.startsWith("v1,")) continue;
    let sig: Uint8Array<ArrayBuffer>;
    try {
      sig = decodeBase64(part.slice(3));
    } catch {
      continue;
    }
    if (await crypto.subtle.verify("HMAC", key, sig, signed)) return;
  }
  throw new Error("herald: webhook signature mismatch");
}
