const DEFAULT_TIMEOUT_MS = 10_000;
const MAX_RECIPIENT_KEY_CHARS = 160;

export function inboundURL(baseURL) {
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
	url.pathname = `${url.pathname.replace(/\/+$/, "")}/v1/inbound`;
	url.search = "";
	url.hash = "";
	return url;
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
	try {
		return await response.json();
	} catch {
		return {};
	}
}

// The order is the point: R2 commits before herald is called, and this function
// throws rather than acknowledging when either write fails. Cloudflare then
// answers the sending server with a temporary error, so delivery is retried.
export async function storeThenPush(message, env, fetchImpl = fetch) {
	if (!env.RAW_MAIL) {
		throw new Error("RAW_MAIL R2 binding is not configured");
	}
	if (!env.HERALD_API_KEY) {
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
		accepted = await pushToHerald(raw, message.to, env.HERALD_URL, env.HERALD_API_KEY, fetchImpl);
	} catch (error) {
		const reason = error instanceof Error ? error.message : String(error);
		throw new Error(`herald push failed after R2 backup at ${key}: ${reason}`, { cause: error });
	}
	return { key, id: accepted.id };
}

export default {
	async email(message, env) {
		await storeThenPush(message, env);
	},
};
