import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";

import { backupKey, inboundURL, storeThenPush } from "../src/index.js";

function emailMessage(raw) {
	const bytes = typeof raw === "string" ? new TextEncoder().encode(raw) : raw;
	return {
		from: "sender@example.com",
		to: "inbound@example.com",
		headers: new Headers(),
		raw: new Response(bytes).body,
		rawSize: bytes.byteLength,
	};
}

async function listen(handler) {
	const server = http.createServer(handler);
	await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
	return {
		server,
		url: `http://127.0.0.1:${server.address().port}`,
		close: () => new Promise((resolve) => server.close(resolve)),
	};
}

test("inboundURL keeps a base path and appends the API route", () => {
	assert.equal(inboundURL("https://mail.example.test/herald/").toString(), "https://mail.example.test/herald/v1/inbound");
});

test("inboundURL refuses plain http off loopback so the key is not exposed", () => {
	assert.throws(() => inboundURL("http://mail.example.test"), /https/);
});

test("backupKey is date-partitioned, recipient-scoped, and an eml object", () => {
	const key = backupKey({ to: "Inbound+List@Example.COM" }, new Date("2026-12-09T12:00:00Z"), "id-1");
	assert.equal(key, "2026-12-09/inbound+list@example.com/id-1.eml");
});

test("stores raw in R2 before posting byte-identical bytes to herald", async () => {
	const raw = new TextEncoder().encode("From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: R2 first\r\n\r\nbody \x01\r\n");
	const calls = [];
	let stored;
	const bucket = {
		async put(key, body, options) {
			calls.push(["r2", key]);
			stored = { body, options };
		},
	};
	let seenBody;
	const server = await listen((req, res) => {
		const chunks = [];
		req.on("data", (chunk) => chunks.push(chunk));
		req.on("end", () => {
			calls.push(["herald", req.url]);
			assert.equal(req.method, "POST");
			assert.equal(req.headers.authorization, "Bearer hk_test_inbound");
			assert.equal(req.headers["content-type"], "message/rfc822");
			assert.equal(req.headers["x-herald-rcpt-to"], "inbound@example.com");
			seenBody = Buffer.concat(chunks);
			res.writeHead(202, { "content-type": "application/json" });
			res.end(JSON.stringify({ id: "in_test" }));
		});
	});
	try {
		const result = await storeThenPush(emailMessage(raw), {
			RAW_MAIL: bucket,
			HERALD_URL: server.url,
			HERALD_API_KEY: "hk_test_inbound",
		});
		assert.equal(result.id, "in_test");
		assert.equal(calls.length, 2);
		assert.equal(calls[0][0], "r2");
		assert.equal(calls[1][0], "herald");
		assert.deepEqual(Buffer.from(stored.body), Buffer.from(raw));
		assert.deepEqual(seenBody, Buffer.from(raw));
	} finally {
		await server.close();
	}
});

test("a herald failure throws so Cloudflare returns a temporary SMTP error", async () => {
	const server = await listen((req, res) => {
		res.writeHead(503, { "content-type": "application/json" });
		res.end(JSON.stringify({ error: { code: "unavailable" } }));
	});
	try {
		await assert.rejects(
			storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n"), {
				RAW_MAIL: { async put() {} },
				HERALD_URL: server.url,
				HERALD_API_KEY: "hk_test_inbound",
			}),
			/^Error: herald inbound answered HTTP 503$/,
		);
	} finally {
		await server.close();
	}
});

test("an R2 failure prevents the herald call", async () => {
	let heraldCalls = 0;
	await assert.rejects(
		storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n"), {
			RAW_MAIL: {
				async put() {
					throw new Error("r2 unavailable");
				},
			},
			HERALD_URL: "https://mail.example.test",
			HERALD_API_KEY: "hk_test_inbound",
		}, async () => {
			heraldCalls += 1;
			return new Response("{}", { status: 202 });
		}),
		/r2 unavailable/,
	);
	assert.equal(heraldCalls, 0);
});
