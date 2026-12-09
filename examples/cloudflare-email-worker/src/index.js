const DEFAULT_TIMEOUT_MS = 10_000;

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

export function backupKey(message, now = new Date(), random = crypto.randomUUID()) {
	const day = now.toISOString().slice(0, 10);
	const recipient = message.to.toLowerCase().replace(/[^a-z0-9@._+-]+/g, "_") || "unknown";
	return `${day}/${recipient}/${random}.eml`;
}

export async function pushToHerald(raw, recipient, baseURL, apiKey, fetchImpl = fetch) {
	const response = await fetchImpl(inboundURL(baseURL), {
		method: "POST",
		headers: {
			authorization: `Bearer ${apiKey}`,
			"content-type": "message/rfc822",
			"x-herald-rcpt-to": recipient,
		},
		body: raw,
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
	const accepted = await pushToHerald(raw, message.to, env.HERALD_URL, env.HERALD_API_KEY, fetchImpl);
	return { key, id: accepted.id };
}

export default {
	async email(message, env) {
		await storeThenPush(message, env);
	},
};
