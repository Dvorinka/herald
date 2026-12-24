import { test } from "node:test";
import assert from "node:assert/strict";
import { createHmac } from "node:crypto";

// Minimal fetch double capturing the request; no server needed.
async function run() {
  const { Herald } = await import("../dist/index.js");
  let seen;
  const fake = async (url, init) => {
    seen = { url, init };
    return {
      ok: true,
      status: 202,
      json: async () => ({ id: "em_1", status: "queued" }),
    };
  };
  const h = new Herald({ baseURL: "http://herald.test/", apiKey: "hk_test_x", fetch: fake });
  const out = await h.sendEmail(
    { from: "a@b.co", to: ["c@d.co"], subject: "hi", text: "x" },
    { idempotencyKey: "k-1" },
  );
  assert.equal(out.id, "em_1");
  assert.equal(seen.url, "http://herald.test/v1/emails");
  assert.equal(seen.init.headers["idempotency-key"], "k-1");
  assert.equal(seen.init.headers.authorization, "Bearer hk_test_x");
}

test("sendEmail posts with bearer auth and Idempotency-Key", run);

test("resource groups map to /v1 paths and send Herald-Project", async () => {
  const { Herald } = await import("../dist/index.js");
  let seen;
  const fake = async (url, init = {}) => {
    seen = { url, init };
    return {
      ok: true,
      status: 200,
      json: async () => ({ id: "x_1", status: "ok", data: [], next_cursor: "cur_2" }),
      text: async () => "From: a@b.co\r\n\r\nhello",
      arrayBuffer: async () => new TextEncoder().encode("From: a@b.co\r\n\r\nhello").buffer,
    };
  };
  const h = new Herald({ baseURL: "http://herald.test", apiKey: "hk_test_x", project: "acme", fetch: fake });
  const cases = [
    [() => h.emails.cancel("em_1"), "POST", "/v1/emails/em_1/cancel"],
    [() => h.emails.resend("em_1"), "POST", "/v1/emails/em_1/resend"],
    [() => h.emails.batch([{ from: "a@b.co", to: ["c@d.co"], text: "x" }]), "POST", "/v1/emails/batch"],
    [() => h.inbound.list({ limit: "5" }), "GET", "/v1/inbound?limit=5"],
    [() => h.inbound.reprocess("in_1"), "POST", "/v1/inbound/in_1/reprocess"],
    [() => h.domains.create({ name: "mail.acme.test" }), "POST", "/v1/domains"],
    [() => h.domains.records("d_1"), "GET", "/v1/domains/d_1/records"],
    [() => h.domains.verify("d_1"), "POST", "/v1/domains/d_1/verify"],
    [() => h.domains.healthHistory("d_1"), "GET", "/v1/domains/d_1/health-history"],
    [() => h.suppressions.create({ reason: "blocked" }), "POST", "/v1/suppressions"],
    [() => h.suppressions.remove("s_1"), "DELETE", "/v1/suppressions/s_1"],
    [() => h.webhooks.list(), "GET", "/v1/webhook-endpoints"],
    [() => h.webhooks.deliveries("we_1"), "GET", "/v1/webhook-endpoints/we_1/deliveries"],
    [() => h.webhooks.replayDelivery("wd_1"), "POST", "/v1/webhook-deliveries/wd_1/replay"],
    [() => h.templates.preview("t_1", { variables: { n: "x" } }), "POST", "/v1/templates/t_1/preview"],
    [() => h.contacts.list(), "GET", "/v1/contacts"],
    [() => h.broadcasts.get("b_1"), "GET", "/v1/broadcasts/b_1"],
    [() => h.stats({ range: "24h" }), "GET", "/v1/stats?range=24h"],
    [() => h.search("acme"), "GET", "/v1/search?q=acme"],
    [() => h.auditLog(), "GET", "/v1/audit-log"],
    [() => h.sms.send({ to: "+1000", body: "hi" }, { idempotencyKey: "sms-k" }), "POST", "/v1/sms/messages"],
    [() => h.sms.listInbound(), "GET", "/v1/sms/inbound"],
    [() => h.push.send({ subscription_id: "ps_1", title: "t", body: "b" }), "POST", "/v1/push/messages"],
    [() => h.push.list(), "GET", "/v1/push/messages"],
    [() => h.providers.list(), "GET", "/v1/providers"],
    [() => h.inbound.listAddresses(), "GET", "/v1/inbound-addresses"],
    [() => h.inbound.getAddress("in_a_1"), "GET", "/v1/inbound-addresses/in_a_1"],
    [() => h.inbound.createAddress({ domain: "in.acme.test", expires_in: 3600 }), "POST", "/v1/inbound-addresses"],
    [() => h.inbound.deleteAddress("in_a_1"), "DELETE", "/v1/inbound-addresses/in_a_1"],
  ];
  for (const [fn, method, path] of cases) {
    await fn();
    assert.equal(seen.init.method ?? "GET", method, path);
    assert.equal(new URL(seen.url).pathname + new URL(seen.url).search, path);
    assert.equal(seen.init.headers["herald-project"], "acme", path);
  }
  const raw = await h.inbound.getRaw("in_1");
  // getRaw uses arrayBuffer, so the fake must supply it; text() is not used.
  assert.ok(raw instanceof Uint8Array || raw.length !== undefined);
  assert.equal(new TextDecoder().decode(raw), "From: a@b.co\r\n\r\nhello");
  // Cursor pagination surface: list responses carry next_cursor untouched.
  const page = await h.emails.list({ cursor: "cur_1" });
  assert.equal(page.next_cursor, "cur_2");
  assert.ok(seen.url.includes("cursor=cur_1"));
});

function sign(secretB64, id, ts, body) {
  const mac = createHmac("sha256", Buffer.from(secretB64, "base64"));
  mac.update(`${id}.${ts}.`);
  mac.update(body);
  return "v1," + mac.digest("base64");
}

test("verifyWebhookSignature valid, rotated, tampered, expired", async () => {
  const { verifyWebhookSignature } = await import("../dist/index.js");
  const secret = "whsec_" + Buffer.from("01234567890123456789012345678901").toString("base64");
  const other = "whsec_" + Buffer.from("abcdefghijklmnopqrstuvwxyzabcdef").toString("base64");
  const body = '{"type":"email.sent"}';
  const ts = String(Math.floor(Date.now() / 1000));
  const good = sign(secret.slice(6), "msg_1", ts, body);
  await verifyWebhookSignature(secret, "msg_1", ts, body, good);
  const rotated = sign(other.slice(6), "msg_1", ts, body) + " " + good;
  await verifyWebhookSignature(secret, "msg_1", ts, body, rotated);
  await assert.rejects(() => verifyWebhookSignature(secret, "msg_1", ts, "tampered", good));
  await assert.rejects(() => verifyWebhookSignature(other, "msg_1", ts, body, good));
  const old = String(Math.floor(Date.now() / 1000) - 3600);
  await assert.rejects(() =>
    verifyWebhookSignature(secret, "msg_1", old, body, sign(secret.slice(6), "msg_1", old, body)),
  );
});

test("inbound.getRaw returns non-UTF-8 bytes byte-identical", async () => {
  const { Herald } = await import("../dist/index.js");
  const bytes = new Uint8Array([0xff, 0x00, 0xfe, 0x41]);
  const fake = async () => ({
    ok: true,
    status: 200,
    arrayBuffer: async () => bytes.buffer,
    text: async () => {
      throw new Error("text() must not be used for raw");
    },
  });
  const h = new Herald({ baseURL: "http://herald.test", apiKey: "k", fetch: fake });
  const raw = await h.inbound.getRaw("in_1");
  assert.deepEqual([...raw], [0xff, 0x00, 0xfe, 0x41]);
});

test("webhooks.create returns secret and domains records carry Domain object", async () => {
  const { Herald } = await import("../dist/index.js");
  let payload;
  const fake = async (url, init = {}) => {
    if (url.endsWith("/v1/webhook-endpoints")) {
      payload = JSON.parse(init.body);
      return {
        ok: true,
        status: 201,
        json: async () => ({ id: "we_1", url: "https://x.test/h", events: ["email.sent"], status: "enabled", secret: "whsec_created" }),
      };
    }
    return {
      ok: true,
      status: 200,
      json: async () => ({
        domain: { id: "d_1", name: "mail.acme.test", status: "verified" },
        records: [],
        instructions: [],
      }),
    };
  };
  const h = new Herald({ baseURL: "http://herald.test", apiKey: "k", fetch: fake });
  const wh = await h.webhooks.create({ url: "https://x.test/h", events: ["email.sent"] });
  assert.equal(wh.secret, "whsec_created");
  assert.equal(wh.id, "we_1");
  const recs = await h.domains.records("d_1");
  assert.equal(recs.domain.id, "d_1");
  assert.equal(recs.domain.name, "mail.acme.test");
  const ver = await h.domains.verify("d_1");
  assert.equal(ver.domain.status, "verified");
});

test("emails.batch serializes per-item idempotency_key", async () => {
  const { Herald } = await import("../dist/index.js");
  let body;
  const fake = async (url, init = {}) => {
    body = JSON.parse(init.body);
    return { ok: true, status: 200, json: async () => ({ data: [] }) };
  };
  const h = new Herald({ baseURL: "http://herald.test", apiKey: "k", fetch: fake });
  await h.emails.batch([
    { from: "a@b.co", to: ["c@d.co"], text: "x", idempotency_key: "batch-k1" },
    { from: "a@b.co", to: ["c@d.co"], text: "y" },
  ]);
  assert.equal(body.emails[0].idempotency_key, "batch-k1");
  assert.equal(body.emails[1].idempotency_key, undefined);
});
