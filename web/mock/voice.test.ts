import { IncomingMessage } from "node:http";
import { Socket } from "node:net";

import { afterEach, describe, expect, it } from "vitest";

import { addProject, removeProject } from "./data.ts";
import { createVoiceRoutes, type VoiceDeps, type VoiceRoute } from "./voice.ts";

const SLUG = "voice-mock-test";

class MockHttpError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

afterEach(() => {
  removeProject(SLUG);
});

function get(value: unknown, key: string): unknown {
  const boxed = Object(value);
  return key in boxed ? Reflect.get(boxed, key) : undefined;
}

function idsOf(value: unknown): unknown[] {
  const data = get(value, "data");
  return Array.isArray(data) ? data.map((item) => get(item, "id")) : [];
}

function fixture() {
  const s = addProject(SLUG, "Voice Test");
  let currentBody = {};
  const deps: VoiceDeps = {
    storeFor: () => s,
    readJson: async () => currentBody,
    HttpError: MockHttpError,
    newId: (prefix) => `${prefix}test1234`,
    iso: (t) => new Date(t).toISOString(),
    page: (items) => ({ data: items, next_cursor: null }),
  };
  const routes = createVoiceRoutes(deps);
  let counter = 0;
  const call = async (
    method: string,
    path: string,
    opts: { body?: object; key?: string; headers?: Record<string, string> } = {},
  ) => {
    currentBody = opts.body ?? {};
    const pathname = path.split("?")[0] ?? path;
    const route = routes.find(([m, re]: VoiceRoute) => m === method && re.test(pathname));
    if (!route) throw new Error(`no route for ${method} ${path}`);
    const match = route[1].exec(pathname);
    if (!match) throw new Error(`no regex match for ${path}`);
    const req = new IncomingMessage(new Socket());
    req.headers = { ...opts.headers };
    if (opts.key) req.headers.authorization = `Bearer ${opts.key}`;
    return route[2]([...match], req, new URL(`http://mock${path}`));
  };
  const addSender = async () => {
    counter += 1;
    return call("POST", "/v1/voice/senders", {
      body: {
        kind: "http",
        name: `Bridge ${counter}`,
        from_number: "+14155550100",
        credentials: { callback_secret: "cbsec" },
        config: { endpoint: "https://bridge.example.test/dial", auth_style: "bearer" },
      },
    });
  };
  return { s, call, addSender };
}

describe("voice mock routes", () => {
  it("validates sender credentials and returns credentials_set", async () => {
    const { call } = fixture();
    await expect(
      call("POST", "/v1/voice/senders", {
        body: { kind: "http", name: "Bad Bridge", from_number: "+14155550100", credentials: {}, config: { endpoint: "https://bridge.test/dial" } },
      }),
    ).rejects.toMatchObject({ status: 400, code: "invalid_request" });
    const [status, created] = await call("POST", "/v1/voice/senders", {
      body: {
        kind: "twilio",
        name: "Twilio",
        from_number: "+1 (415) 555-0100",
        credentials: { account_sid: "AC1", auth_token: "tok" },
      },
    });
    expect(status).toBe(201);
    expect(created).toMatchObject({ kind: "twilio", from_number: "+14155550100", credentials_set: true });
  });

  it("isolates test-mode calls, never queues them live, and honours DNC", async () => {
    const { s, call, addSender } = fixture();
    await expect(call("POST", "/v1/voice/calls", { key: "hk_live_test", body: { to: "+14155550111", tts_text: "Hi" } })).rejects.toMatchObject({
      status: 400,
      code: "no_voice_sender",
    });
    const [sentStatus] = await addSender();
    expect(sentStatus).toBe(201);
    const [testStatus, testCall] = await call("POST", "/v1/voice/calls", {
      key: "hk_test_abc",
      body: { to: "+1 415 555 0111", tts_text: "Hello" },
    });
    expect(testStatus).toBe(201);
    expect(testCall).toMatchObject({ status: "test", mode: "test", to: "+14155550111" });
    const [, live] = await call("POST", "/v1/voice/calls", { body: { to: "+14155550112", tts_text: "Hello" } });
    expect(live).toMatchObject({ status: "queued", mode: "live" });
    const [, liveList] = await call("GET", "/v1/voice/calls");
    expect(idsOf(liveList)).toEqual([get(live, "id")]);
    const [, testList] = await call("GET", "/v1/voice/calls", { key: "hk_test_abc" });
    expect(idsOf(testList)).toEqual([get(testCall, "id")]);

    s.suppressions.push({
      id: "sup_voice_1",
      type: "voice",
      address: "+14155550133",
      domain: null,
      reason: "DNC",
      notes: null,
      created_at: new Date().toISOString(),
    });
    const [, suppressed] = await call("POST", "/v1/voice/calls", { body: { to: "+14155550133", tts_text: "Blocked" } });
    expect(suppressed).toMatchObject({ status: "suppressed" });
  });

  it("replays idempotent calls and conflicts on changed payloads", async () => {
    const { call, addSender } = fixture();
    await addSender();
    const payload = { to: "+14155550111", tts_text: "Hello", record: false };
    const [firstStatus, first] = await call("POST", "/v1/voice/calls", { body: payload, headers: { "idempotency-key": "vc-key-1" } });
    expect(firstStatus).toBe(201);
    const [replayStatus, replay] = await call("POST", "/v1/voice/calls", { body: payload, headers: { "idempotency-key": "vc-key-1" } });
    expect(replayStatus).toBe(200);
    expect(get(replay, "id")).toBe(get(first, "id"));
    await expect(
      call("POST", "/v1/voice/calls", { body: { ...payload, tts_text: "Changed" }, headers: { "idempotency-key": "vc-key-1" } }),
    ).rejects.toMatchObject({ status: 409, code: "idempotency_conflict" });
  });

  it("cancels queued calls only and serves sanitized recordings", async () => {
    const { s, call, addSender } = fixture();
    await addSender();
    const [, created] = await call("POST", "/v1/voice/calls", { body: { to: "+14155550112", tts_text: "Hi" } });
    const id = String(get(created, "id"));
    const [, canceled] = await call("POST", `/v1/voice/calls/${id}/cancel`);
    expect(canceled).toMatchObject({ status: "canceled" });
    await expect(call("POST", `/v1/voice/calls/${id}/cancel`)).rejects.toMatchObject({ status: 409, code: "voice_call_not_cancelable" });
    await expect(call("GET", `/v1/voice/calls/${id}/recording`)).rejects.toMatchObject({ status: 404, code: "recording_not_found" });
    const stored = s.voiceCalls[0];
    if (!stored) throw new Error("call missing");
    stored.recording_url = "https://recordings.example.test/call.mp3";
    const [recStatus, audio, type, headers] = await call("GET", `/v1/voice/calls/${id}/recording`);
    expect(recStatus).toBe(200);
    expect(type).toBe("audio/mpeg");
    expect(headers).toMatchObject({ "X-Content-Type-Options": "nosniff", "Content-Disposition": `inline; filename="call-${id}.mp3"` });
    expect(String(audio)).toContain("mock-voice-recording");
  });

  it("lists and fetches inbound call records", async () => {
    const { s, call } = fixture();
    s.voiceInbound.push({
      id: "vcin_mock_1",
      sender_id: null,
      from_number: "+14155550177",
      to_number: "+14155550100",
      provider_call_id: "CA-in-1",
      status: "completed",
      duration_seconds: 42,
      recording_url: null,
      digits: "123",
      raw_payload: { Direction: "inbound" },
      created_at: new Date().toISOString(),
    });
    const [, list] = await call("GET", "/v1/voice/inbound?from_number=%2B14155550177");
    expect(idsOf(list)).toEqual(["vcin_mock_1"]);
    const [, one] = await call("GET", "/v1/voice/inbound/vcin_mock_1");
    expect(one).toMatchObject({ id: "vcin_mock_1", digits: "123" });
    await expect(call("GET", "/v1/voice/inbound/vcin_missing")).rejects.toMatchObject({ status: 404 });
  });
});
