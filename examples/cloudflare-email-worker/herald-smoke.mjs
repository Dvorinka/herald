import { storeThenPush } from "./src/index.js";

for (const name of ["HERALD_BASE_URL", "HERALD_INBOUND_KEY", "SMOKE_RAW_B64"]) {
	if (!process.env[name]) {
		throw new Error(`${name} is required`);
	}
}

const raw = Buffer.from(process.env.SMOKE_RAW_B64, "base64");
if (raw.length === 0) {
	throw new Error("SMOKE_RAW_B64 decoded to an empty message");
}

const writes = [];
const bucket = {
	async put(key, body) {
		writes.push(Buffer.from(body));
	},
};

const message = {
	from: "sender@example.com",
	to: "inbound@example.com",
	headers: new Headers(),
	raw: new Response(raw).body,
	rawSize: raw.byteLength,
};

const accepted = await storeThenPush(message, {
	RAW_MAIL: bucket,
	HERALD_URL: process.env.HERALD_BASE_URL,
	HERALD_API_KEY: process.env.HERALD_INBOUND_KEY,
});

if (writes.length !== 1) {
	throw new Error(`expected one R2 backup write, got ${writes.length}`);
}

console.log(JSON.stringify({
	id: accepted.id || "",
	r2Writes: writes.length,
	backupBase64: writes[0].toString("base64"),
}));
