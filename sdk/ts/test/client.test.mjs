import { test } from "node:test";
import assert from "node:assert/strict";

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
