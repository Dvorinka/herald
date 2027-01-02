import { describe, expect, it } from "vitest";

import { detectProviderFromSecret, parseAppleP8File, parseFirebaseServiceAccount } from "./smart-connect";

describe("smart-connect parsers", () => {
  it("detects provider API keys and SMTP URIs", () => {
    expect(detectProviderFromSecret("re_12345")).toEqual({ kind: "resend", apiKey: "re_12345" });
    expect(detectProviderFromSecret("SG.abc")).toEqual({ kind: "sendgrid", apiKey: "SG.abc" });
    expect(detectProviderFromSecret("key-abc")).toEqual({ kind: "mailgun", apiKey: "key-abc" });
    expect(detectProviderFromSecret("xkeysib-abc")).toEqual({ kind: "brevo", apiKey: "xkeysib-abc" });
    expect(detectProviderFromSecret("smtps://alice:s3cr%40t@smtp.example.com:465")).toEqual({
      kind: "smtp",
      host: "smtp.example.com",
      port: "465",
      username: "alice",
      password: "s3cr@t",
      security: "tls",
    });
    expect(detectProviderFromSecret("unknown")).toBeNull();
  });

  it("parses Firebase service account JSON and Apple .p8 files", () => {
    const fcm = parseFirebaseServiceAccount(JSON.stringify({ project_id: "p1", client_email: "a@b.iam", private_key: "PEM" }));
    expect(fcm).toEqual({ projectId: "p1", clientEmail: "a@b.iam", privateKey: "PEM" });
    const p8 = parseAppleP8File("AuthKey_AB12CD34EF.p8", "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----");
    expect(p8?.keyId).toBe("AB12CD34EF");
    expect(p8?.privateKey).toContain("BEGIN PRIVATE KEY");
  });
});
