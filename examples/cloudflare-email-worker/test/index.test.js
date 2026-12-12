import assert from "node:assert/strict";
import http from "node:http";
import test from "node:test";

import { backupKey, inboundURL, pushSourceURL, storeThenPush } from "../src/index.js";

const testAPIKey = "test-inbound-key";

function emailMessage(raw, to = "inbound@example.com") {
	const bytes = typeof raw === "string" ? new TextEncoder().encode(raw) : raw;
	return {
		from: "sender@example.com",
		to,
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

test("backupKey is date-partitioned, recipient-scoped, encoded, and an eml object", () => {
	const key = backupKey({ to: "Inbound+List@Example.COM" }, new Date("2026-12-09T12:00:00Z"), "id-1");
	assert.equal(key, "2026-12-09/inbound%2Blist%40example.com/id-1.eml");
});

test("backupKey cannot be shaped by commas or control characters", () => {
	const key = backupKey({ to: "a,b\r\nx@example.com" }, new Date("2026-12-09T12:00:00Z"), "id-1");
	assert.equal(key, "2026-12-09/a%2Cb%0D%0Ax%40example.com/id-1.eml");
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
			assert.equal(req.headers.authorization, `Bearer ${testAPIKey}`);
			assert.equal(req.headers["content-type"], "application/json");
			assert.equal(req.headers["x-herald-rcpt-to"], undefined);
			const payload = JSON.parse(Buffer.concat(chunks).toString("utf8"));
			assert.deepEqual(payload.recipients, ["inbound@example.com"]);
			seenBody = Buffer.from(payload.raw, "base64");
			res.writeHead(202, { "content-type": "application/json" });
			res.end(JSON.stringify({ id: "in_test" }));
		});
	});
	try {
		const result = await storeThenPush(emailMessage(raw), {
			RAW_MAIL: bucket,
			HERALD_URL: server.url,
			HERALD_API_KEY: testAPIKey,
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

test("a recipient containing a comma stays one JSON recipient", async () => {
	const recipient = "\"quoted,name\"@example.com";
	let seenRecipients;
	const server = await listen((req, res) => {
		const chunks = [];
		req.on("data", (chunk) => chunks.push(chunk));
		req.on("end", () => {
			const payload = JSON.parse(Buffer.concat(chunks).toString("utf8"));
			seenRecipients = payload.recipients;
			res.writeHead(202, { "content-type": "application/json" });
			res.end(JSON.stringify({ id: "in_test" }));
		});
	});
	try {
		await storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n", recipient), {
			RAW_MAIL: { async put() {} },
			HERALD_URL: server.url,
			HERALD_API_KEY: testAPIKey,
		});
		assert.deepEqual(seenRecipients, [recipient]);
	} finally {
		await server.close();
	}
});

test("a herald failure throws with the backup key so Cloudflare returns a temporary SMTP error", async () => {
	const server = await listen((req, res) => {
		res.writeHead(503, { "content-type": "application/json" });
		res.end(JSON.stringify({ error: { code: "unavailable" } }));
	});
	try {
		await assert.rejects(
			storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n"), {
				RAW_MAIL: { async put() {} },
				HERALD_URL: server.url,
				HERALD_API_KEY: testAPIKey,
			}),
			/herald push failed after R2 backup at .*: herald inbound answered HTTP 503/,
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
			HERALD_API_KEY: testAPIKey,
		}, async () => {
			heraldCalls += 1;
			return new Response("{}", { status: 202 });
		}),
		/r2 unavailable/,
	);
	assert.equal(heraldCalls, 0);
});

test("pushSourceURL keeps a base path and appends the source push route", () => {
	assert.equal(
		pushSourceURL("https://mail.example.test/herald/", "ins_src_1").toString(),
		"https://mail.example.test/herald/v1/inbound-sources/ins_src_1/push",
	);
	assert.throws(() => pushSourceURL("http://mail.example.test", "ins_src_1"), /https/);
	assert.throws(() => pushSourceURL("https://mail.example.test", ""), /HERALD_PUSH_SOURCE_ID/);
});

test("push-source mode stores raw in R2, then posts byte-identical MIME with X-Herald-Rcpt-To", async () => {
	const raw = new TextEncoder().encode("From: sender@example.com\r\nTo: inbound@example.com\r\nSubject: Source\r\n\r\nbody \x01\r\n");
	const calls = [];
	let seenBody;
	const server = await listen((req, res) => {
		const chunks = [];
		req.on("data", (chunk) => chunks.push(chunk));
		req.on("end", () => {
			calls.push(["herald", req.url]);
			assert.equal(req.method, "POST");
			assert.equal(req.headers.authorization, "Bearer ins_test-source-token");
			assert.equal(req.headers["content-type"], "message/rfc822");
			assert.equal(req.headers["x-herald-rcpt-to"], "inbound@example.com");
			seenBody = Buffer.concat(chunks);
			res.writeHead(202, { "content-type": "application/json" });
			res.end(JSON.stringify({ id: "in_source" }));
		});
	});
	try {
		const result = await storeThenPush(emailMessage(raw), {
			RAW_MAIL: {
				async put(key) {
					calls.push(["r2", key]);
				},
			},
			HERALD_URL: server.url,
			HERALD_PUSH_SOURCE_ID: "src_1",
			HERALD_SOURCE_TOKEN: "ins_test-source-token",
		});
		assert.equal(result.id, "in_source");
		assert.equal(calls[0][0], "r2");
		assert.deepEqual(calls[1], ["herald", "/v1/inbound-sources/src_1/push"]);
		assert.deepEqual(seenBody, Buffer.from(raw));
	} finally {
		await server.close();
	}
});

test("push-source mode without a source id fails before any herald call", async () => {
	let heraldCalls = 0;
	await assert.rejects(
		storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n"), {
			RAW_MAIL: { async put() {} },
			HERALD_URL: "https://mail.example.test",
			HERALD_SOURCE_TOKEN: "ins_test-source-token",
		}, async () => {
			heraldCalls += 1;
			return new Response("{}", { status: 202 });
		}),
		/HERALD_PUSH_SOURCE_ID is not configured/,
	);
	assert.equal(heraldCalls, 0);
});

test("push-source mode throws on a herald failure so Cloudflare tempfails the SMTP transaction", async () => {
	const server = await listen((req, res) => {
		res.writeHead(503, { "content-type": "application/json" });
		res.end(JSON.stringify({ error: { code: "unavailable" } }));
	});
	try {
		await assert.rejects(
			storeThenPush(emailMessage("From: sender@example.com\r\n\r\nbody\r\n"), {
				RAW_MAIL: { async put() {} },
				HERALD_URL: server.url,
				HERALD_PUSH_SOURCE_ID: "src_1",
				HERALD_SOURCE_TOKEN: "ins_test-source-token",
			}),
			/herald push failed after R2 backup at .*: herald inbound answered HTTP 503/,
		);
	} finally {
		await server.close();
	}
});
