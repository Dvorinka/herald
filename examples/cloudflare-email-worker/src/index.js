// Herald push contract (docs/transports.md, "push": HTTPS):
//
//   - Herald commits the raw message before it answers 202. This Worker
//     therefore acknowledges the SMTP transaction only after herald's 202:
//     returning normally is the accept, throwing is a temporary failure
//     that makes the sending server retry. Never reject permanently
//     (message.setReject) for a herald-side failure: the sender would
//     give up and the mail would be lost.
//   - The R2 backup is written before herald is called, so even a herald
//     outage leaves a replayable copy; a sender retry after recovery is
//     absorbed by herald's SHA-256 dedupe.
//   - Two authenticated shapes, both store-before-acknowledge:
//       API-key mode (default): POST {HERALD_URL}/v1/inbound with
//         `Authorization: Bearer hk_...` (inbound scope only) and a JSON
//         body {"raw": "<base64 RFC822>", "recipients": ["<envelope rcpt>"]}
//       Push-source mode: POST {HERALD_URL}/v1/inbound-sources/{id}/push with
//         `Authorization: Bearer ins_...`, the raw MIME bytes as the body
//         (Content-Type: message/rfc822) and the envelope recipient in
//         X-Herald-Rcpt-To. Cloudflare invokes this handler once per
//         envelope recipient, so the header carries exactly one address.
//         Caveat: herald splits that header on commas, so a quoted-comma
//         localpart ("quoted,name"@example.com) cannot use raw mode;
//         use API-key mode for such addresses.

const DEFAULT_TIMEOUT_MS = 10_000;
const MAX_RECIPIENT_KEY_CHARS = 160;

function heraldURL(baseURL, path) {
	if (!baseURL) {
		throw new Error("HERALD_URL is not configured");
	}
	let url;
	try {
		url = new URL(baseURL);
	} catch {
		throw new Error("HERALD_URL is not a URL");
	}
	const loopback = url.hostname === "localhost" || url.hostname === "127.0.0.1" || url.hostname === "[::1]";
	if (url.protocol !== "https:" && !(url.protocol === "http:" && loopback)) {
		throw new Error("HERALD_URL must use https; plain http is only for loopback tests");
	}
	url.pathname = `${url.pathname.replace(/\/+$/, "")}${path}`;
	url.search = "";
	url.hash = "";
	return url;
}

export function inboundURL(baseURL) {
	return heraldURL(baseURL, "/v1/inbound");
}

export function pushSourceURL(baseURL, sourceID) {
	if (!sourceID) {
		throw new Error("HERALD_PUSH_SOURCE_ID is not configured");
	}
	return heraldURL(baseURL, `/v1/inbound-sources/${encodeURIComponent(sourceID)}/push`);
}

function recipientKeyPart(recipient) {
	let encoded = "";
	for (const byte of new TextEncoder().encode(recipient.toLowerCase())) {
		const ascii = (byte >= 48 && byte <= 57) || (byte >= 97 && byte <= 122) || byte === 45 || byte === 46 || byte === 95;
		encoded += ascii ? String.fromCharCode(byte) : `%${byte.toString(16).padStart(2, "0").toUpperCase()}`;
	}
	return encoded.slice(0, MAX_RECIPIENT_KEY_CHARS) || "unknown";
}

export function backupKey(message, now = new Date(), random = crypto.randomUUID()) {
	const day = now.toISOString().slice(0, 10);
	return `${day}/${recipientKeyPart(message.to)}/${random}.eml`;
}

function base64Encode(buffer) {
	const bytes = new Uint8Array(buffer);
	let binary = "";
	for (let offset = 0; offset < bytes.length; offset += 0x8000) {
		binary += String.fromCharCode(...bytes.subarray(offset, offset + 0x8000));
	}
	return btoa(binary);
}

async function acceptedJSON(response) {
	try {
		return await response.json();
	} catch {
		return {};
	}
}

// API-key mode: JSON/base64 push to POST /v1/inbound.
export async function pushToHerald(raw, recipient, baseURL, apiKey, fetchImpl = fetch) {
	const response = await fetchImpl(inboundURL(baseURL), {
		method: "POST",
		headers: {
			authorization: `Bearer ${apiKey}`,
			"content-type": "application/json",
		},
		body: JSON.stringify({ raw: base64Encode(raw), recipients: [recipient] }),
		signal: AbortSignal.timeout(DEFAULT_TIMEOUT_MS),
	});
	if (!response.ok) {
		throw new Error(`herald inbound answered HTTP ${response.status}`);
	}
	return acceptedJSON(response);
}

// Push-source mode: raw MIME + X-Herald-Rcpt-To to
// POST /v1/inbound-sources/{id}/push, authorized by the source's ins_ token.
export async function pushToHeraldSource(raw, recipient, baseURL, sourceID, token, fetchImpl = fetch) {
	const response = await fetchImpl(pushSourceURL(baseURL, sourceID), {
		method: "POST",
		headers: {
			authorization: `Bearer ${token}`,
			"content-type": "message/rfc822",
			"x-herald-rcpt-to": recipient,
		},
		body: raw,
		signal: AbortSignal.timeout(DEFAULT_TIMEOUT_MS),
	});
	if (!response.ok) {
		throw new Error(`herald inbound answered HTTP ${response.status}`);
	}
	return acceptedJSON(response);
}

// The order is the point: R2 commits before herald is called, and this function
// throws rather than acknowledging when either write fails. Cloudflare then
// answers the sending server with a temporary error, so delivery is retried.
export async function storeThenPush(message, env, fetchImpl = fetch) {
	if (!env.RAW_MAIL) {
		throw new Error("RAW_MAIL R2 binding is not configured");
	}
	// Push-source mode is selected by the presence of the ins_ token; it
	// then requires the source id, so a half-configured Worker fails loudly
	// (and throws before any SMTP accept) instead of pushing unauthenticated.
	const sourceMode = Boolean(env.HERALD_SOURCE_TOKEN);
	if (sourceMode && !env.HERALD_PUSH_SOURCE_ID) {
		throw new Error("HERALD_PUSH_SOURCE_ID is not configured for push-source mode");
	}
	if (!sourceMode && !env.HERALD_API_KEY) {
		throw new Error("HERALD_API_KEY is not configured");
	}
	const raw = await new Response(message.raw).arrayBuffer();
	const key = backupKey(message);
	await env.RAW_MAIL.put(key, raw, {
		httpMetadata: { contentType: "message/rfc822" },
		customMetadata: {
			from: message.from,
			to: message.to,
			size: String(raw.byteLength),
		},
	});
	let accepted;
	try {
		accepted = sourceMode
			? await pushToHeraldSource(raw, message.to, env.HERALD_URL, env.HERALD_PUSH_SOURCE_ID, env.HERALD_SOURCE_TOKEN, fetchImpl)
			: await pushToHerald(raw, message.to, env.HERALD_URL, env.HERALD_API_KEY, fetchImpl);
	} catch (error) {
		const reason = error instanceof Error ? error.message : String(error);
		throw new Error(`herald push failed after R2 backup at ${key}: ${reason}`, { cause: error });
	}
	return { key, id: accepted.id };
}

export default {
	async email(message, env) {
		// Returning normally accepts the message; herald's 202 (after its
		// commit) is the only path that gets here. storeThenPush throws on
		// any R2 or herald failure, which Cloudflare turns into a temporary
		// SMTP error so the sender retries.
		await storeThenPush(message, env);
	},
};
