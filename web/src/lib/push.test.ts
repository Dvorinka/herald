// @vitest-environment node
import { describe, expect, it } from "vitest";

import {
  createPushMessageBody,
  createPushSenderBody,
  endpointHost,
  pushRoleAllows,
  pushScopeAllows,
  senderKindLabel,
  subscriptionBody,
  type PushSender,
  urlBase64ToUint8Array,
} from "./push";

describe("pushScopeAllows", () => {
  it("never lets legacy bundles imply push scopes", () => {
    expect(pushScopeAllows(["admin"], "write")).toBe(true);
    expect(pushScopeAllows(["read"], "read")).toBe(false);
    expect(pushScopeAllows(["send"], "send")).toBe(false);
    expect(pushScopeAllows(["inbound"], "write")).toBe(false);
    expect(pushScopeAllows(["push:read"], "read")).toBe(true);
    expect(pushScopeAllows(["push:read"], "send")).toBe(false);
    expect(pushScopeAllows(["push:send"], "write")).toBe(false);
    expect(pushScopeAllows(["push:write"], "write")).toBe(true);
  });
});

describe("pushRoleAllows", () => {
  it("viewers get nothing, other roles get every push action", () => {
    expect(pushRoleAllows("viewer", "read")).toBe(false);
    expect(pushRoleAllows("developer", "read")).toBe(true);
    expect(pushRoleAllows("developer", "send")).toBe(true);
    expect(pushRoleAllows("owner", "write")).toBe(true);
    expect(pushRoleAllows(undefined, "read")).toBe(false);
  });
});

describe("urlBase64ToUint8Array", () => {
  it("decodes a 65-byte uncompressed-point-shaped VAPID key", () => {
    const bytes = new Uint8Array(65);
    bytes[0] = 4;
    for (let i = 1; i < 65; i++) bytes[i] = i;
    const b64url = Buffer.from(bytes).toString("base64url");
    expect(urlBase64ToUint8Array(b64url)).toEqual(bytes);
  });
  it("handles padding and url-safe characters", () => {
    expect([...urlBase64ToUint8Array("-_8")]).toEqual([0xfb, 0xff]);
  });
});

describe("endpointHost", () => {
  it("returns the host of a push endpoint", () => {
    expect(endpointHost("https://fcm.googleapis.com/fcm/send/abc")).toBe("fcm.googleapis.com");
    expect(endpointHost("not a url")).toBe("not a url");
  });
});

describe("request bodies", () => {
  it("builds a subscription body with keys and optional user agent", () => {
    expect(subscriptionBody({ endpoint: "https://push.example/x", keys: { p256dh: "p", auth: "a" } }, "UA")).toEqual({
      endpoint: "https://push.example/x",
      keys: { p256dh: "p", auth: "a" },
      user_agent: "UA",
    });
    expect(subscriptionBody({ endpoint: "https://push.example/x", keys: { p256dh: "p", auth: "a" } })).toEqual({
      endpoint: "https://push.example/x",
      keys: { p256dh: "p", auth: "a" },
    });
  });
  it("builds a message body with an optional url", () => {
    expect(createPushMessageBody({ subscriptionId: "pushsub_1", title: " T ", body: "B" })).toEqual({
      subscription_id: "pushsub_1", title: "T", body: "B",
    });
    expect(createPushMessageBody({ subscriptionId: "pushsub_1", title: "T", body: "B", url: " /inbox " })).toEqual({
      subscription_id: "pushsub_1", title: "T", body: "B", url: "/inbox",
    });
  });
  it("carries the bound sender_id into a send body", () => {
    expect(createPushMessageBody({ subscriptionId: "pushsub_1", senderId: "pushsnd_1", title: "T", body: "B" })).toEqual({
      subscription_id: "pushsub_1", sender_id: "pushsnd_1", title: "T", body: "B",
    });
  });
  it("builds FCM and APNs sender-create bodies", () => {
    expect(createPushSenderBody({
      name: " App ", kind: "fcm", config: { project_id: "p1" },
      credentials: { service_account_email: " svc@p.iam ", private_key: "PEM" },
    })).toEqual({
      name: "App", kind: "fcm", config: { project_id: "p1" },
      credentials: { private_key: "PEM", service_account_email: "svc@p.iam" },
    });
    expect(createPushSenderBody({
      name: "iOS", kind: "apns", config: { team_id: "T", key_id: "K", bundle_id: "com.example.app", production: true },
      credentials: { private_key: "PEM" },
    })).toEqual({
      name: "iOS", kind: "apns",
      config: { team_id: "T", key_id: "K", bundle_id: "com.example.app", production: true },
      credentials: { private_key: "PEM" },
    });
  });
  it("labels subscription delivery paths", () => {
    const senders: PushSender[] = [{
      id: "pushsnd_1", kind: "fcm", name: "App", enabled: true,
      config: { project_id: "p1" }, credentials_set: true, created_at: "", updated_at: "",
    }];
    expect(senderKindLabel({ sender_id: null }, senders)).toBe("WebPush");
    expect(senderKindLabel({}, senders)).toBe("WebPush");
    expect(senderKindLabel({ sender_id: "pushsnd_1" }, senders)).toBe("FCM");
    expect(senderKindLabel({ sender_id: "pushsnd_unknown" }, senders)).toBe("pushsnd_unknown");
  });
});
