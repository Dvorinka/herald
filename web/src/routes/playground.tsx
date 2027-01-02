import { Select } from "@/components/ui/select";
import { Copy, Mail, MessageSquareText, PhoneCall, Send, ShieldCheck, Terminal, Webhook } from "lucide-react";
import { useState, type FormEvent } from "react";
import { Link } from "react-router";
import { toast } from "sonner";

import { ApiError, csrfToken, type Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useEventStream } from "@/api/queries/events";
import { useTestWebhook, useWebhookEndpoints } from "@/api/queries/webhooks";
import { CopyButton } from "@/components/brand/copy-button";
import { Kbd, Mark } from "@/components/brand/marks";
import { CurlButton, LiveIndicator, PageHead, Seg, Tabs } from "@/components/common";
import { eventWords } from "@/components/timeline";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { NumberField } from "@/components/ui/number-field";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatRelative } from "@/lib/format";
import { t, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { normalizeE164 } from "@/lib/voice";
import { routeForId } from "@/shell/nav";

type Channel = "email" | "sms" | "voice" | "otp";
type CheckResult = Schemas["CheckVerificationResult"];

async function playgroundRequest<T>(
  project: string,
  sandboxKey: string,
  method: string,
  path: string,
  body?: unknown,
): Promise<T> {
  const headers = new Headers();
  if (body !== undefined) headers.set("Content-Type", "application/json");
  headers.set("Herald-Project", project);
  if (sandboxKey !== "") {
    if (!sandboxKey.startsWith("hk_test_")) {
      throw new ApiError(0, "invalid_key", t("Test-mode keys start with hk_test_."));
    }
    headers.set("Authorization", `Bearer ${sandboxKey}`);
  } else {
    const csrf = csrfToken();
    if (csrf && method !== "GET") headers.set("X-Herald-CSRF", csrf);
  }
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      headers,
      credentials: sandboxKey !== "" ? "omit" : "include",
      ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
    });
  } catch (e) {
    throw new ApiError(0, "network_error", e instanceof Error ? e.message : t("The request did not reach herald."));
  }
  const text = await res.text();
  let parsed: unknown;
  try {
    parsed = text ? JSON.parse(text) : undefined;
  } catch {
    parsed = undefined;
  }
  if (!res.ok) {
    const rawError = parsed && typeof parsed === "object" && "error" in parsed ? parsed.error : undefined;
    // SAFETY: rawError is inspected field by field below; only matching string fields are read.
    const err = rawError && typeof rawError === "object"
      ? (rawError as { code?: unknown; message?: unknown; request_id?: unknown })
      : undefined;
    throw new ApiError(
      res.status,
      typeof err?.code === "string" ? err.code : `http_${res.status}`,
      typeof err?.message === "string" ? err.message : (res.statusText || t("The request failed.")),
      typeof err?.request_id === "string" ? err.request_id : (res.headers.get("x-request-id") ?? undefined),
    );
  }
  // SAFETY: successful response JSON matches the API contract T for this path.
  return parsed as T;
}

function errorText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

function ResultCard({ label, value }: { label: string; value: unknown }) {
  useLocale();
  if (value === null || value === undefined) return null;
  return (
    <section className="card" aria-label={label} data-testid="playground-result">
      <div className="card-head">
        <h2>{label}</h2>
        <span className="meta">{t("API response")}</span>
      </div>
      <pre className="code max-h-64 overflow-auto text-xs">{JSON.stringify(value, null, 2)}</pre>
    </section>
  );
}

export default function Playground() {
  useLocale();
  const project = useProject();
  const me = useMe();
  const endpoints = useWebhookEndpoints();
  const testWebhook = useTestWebhook();

  const [keyInput, setKeyInput] = useState(() => {
    try {
      return sessionStorage.getItem("herald.playground.key") ?? "";
    } catch {
      return "";
    }
  });
  const saveKey = (value: string) => {
    setKeyInput(value);
    try {
      if (value.trim() === "") sessionStorage.removeItem("herald.playground.key");
      else sessionStorage.setItem("herald.playground.key", value.trim());
    } catch {
      // storage blocked: key lives in memory for this tab only
    }
  };
  const sandboxKey = keyInput.trim();
  const sandbox = sandboxKey !== "";
  const invalidKey = sandbox && !sandboxKey.startsWith("hk_test_");

  const [channel, setChannel] = useState<Channel>("email");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<{ label: string; value: unknown } | null>(null);

  const [emailTo, setEmailTo] = useState("");
  const [emailFrom, setEmailFrom] = useState("");
  const [emailSubject, setEmailSubject] = useState(() => t("Test from herald"));
  const [emailText, setEmailText] = useState(() => t("This is a test email sent from the herald dashboard."));

  const [smsTo, setSmsTo] = useState("");
  const [smsBody, setSmsBody] = useState(() => t("Hello from the herald playground."));

  const [voiceTo, setVoiceTo] = useState("");
  const [voiceScript, setVoiceScript] = useState(() => t("Hello, this is a test call from herald."));
  const [voiceRecord, setVoiceRecord] = useState(false);

  const [otpChannel, setOtpChannel] = useState<"email" | "sms" | "voice">("sms");
  const [otpTo, setOtpTo] = useState("");
  const [otpFrom, setOtpFrom] = useState("");
  const [otpSender, setOtpSender] = useState("");
  const [otpBrand, setOtpBrand] = useState("Herald");
  const [otpLength, setOtpLength] = useState("6");
  const [otpTtl, setOtpTtl] = useState("600");
  const [otpMax, setOtpMax] = useState("5");
  const [otpCreated, setOtpCreated] = useState<{ id: string; to: string; channel: string; test_code?: string } | null>(null);
  const [verifyCode, setVerifyCode] = useState("");
  const [verifyResult, setVerifyResult] = useState<CheckResult | null>(null);

  const [events, setEvents] = useState<Schemas["Event"][]>([]);
  const streamState = useEventStream("", "", true, (ev) => {
    setEvents((prev) => (prev.some((x) => x.id === ev.id) ? prev : [ev, ...prev].slice(0, 40)));
  });

  const [endpointId, setEndpointId] = useState("");
  const [delivery, setDelivery] = useState<Schemas["WebhookDelivery"] | null>(null);
  const [webhookError, setWebhookError] = useState<string | null>(null);

  const run = async (label: string, fn: () => Promise<{ label: string; value: unknown } | void>) => {
    setBusy(true);
    setError(null);
    try {
      const out = await fn();
      if (out) setResult(out);
      toast.success(t("Request sent"), { description: label });
    } catch (err) {
      const msg = errorText(err);
      setError(msg);
      toast.error(t("Request failed"), { description: msg });
    } finally {
      setBusy(false);
    }
  };

  const submitEmail = (e: FormEvent) => {
    e.preventDefault();
    void run(t("Email"), async () => {
      const created = await playgroundRequest<Schemas["SendEmailResponse"]>(project, sandboxKey, "POST", "/v1/emails", {
        from: emailFrom.trim(),
        to: [emailTo.trim()],
        subject: emailSubject.trim(),
        text: emailText,
        tags: { kind: "playground" },
      });
      return { label: t("Email queued"), value: created };
    });
  };

  const submitSms = (e: FormEvent) => {
    e.preventDefault();
    if (sandbox) {
      setError(t("Sandbox SMS messages are not supported by the API yet. Use OTP with the SMS channel for sandboxed codes, or clear the test key to send through the dashboard session."));
      return;
    }
    void run(t("SMS"), async () => {
      const created = await playgroundRequest<Schemas["SMSMessage"]>(project, "", "POST", "/v1/sms/messages", {
        to: smsTo.trim(),
        body: smsBody,
      });
      return { label: t("SMS queued"), value: created };
    });
  };

  const submitVoice = (e: FormEvent) => {
    e.preventDefault();
    void run(t("Voice"), async () => {
      if (normalizeE164(voiceTo) === null) throw new Error(t("Enter a valid E.164 phone number like +14155550132."));
      const created = await playgroundRequest<Schemas["VoiceCall"]>(project, sandboxKey, "POST", "/v1/voice/calls", {
        to: voiceTo.trim(),
        tts_text: voiceScript.trim(),
        record: voiceRecord,
      });
      return { label: t("Voice call queued"), value: created };
    });
  };

  const submitOtp = (e: FormEvent) => {
    e.preventDefault();
    void run(t("Verification"), async () => {
      if (otpChannel === "email" && otpFrom.trim() === "") throw new Error(t("from is required for email verifications."));
      if (otpChannel !== "email" && normalizeE164(otpTo) === null) throw new Error(t("Enter a valid E.164 phone number like +14155550132."));
      const otpBody: Schemas["CreateVerificationRequest"] = {
        channel: otpChannel,
        to: otpTo.trim(),
        brand_name: otpBrand.trim() || "Herald",
        code_length: Number(otpLength) || 6,
        ttl_seconds: Number(otpTtl) || 600,
        max_attempts: Number(otpMax) || 5,
      };
      if (otpChannel === "email") otpBody.from = otpFrom.trim();
      else if (otpSender.trim()) otpBody.sender_id = otpSender.trim();
      const created = await playgroundRequest<Schemas["Verification"]>(project, sandboxKey, "POST", "/v1/verifications", otpBody);
      const createdOtp = { id: created.id, to: created.to, channel: created.channel };
      setOtpCreated(created.test_code ? { ...createdOtp, test_code: created.test_code } : createdOtp);
      setVerifyCode(created.test_code ?? "");
      setVerifyResult(null);
      return { label: t("Verification created"), value: created };
    });
  };

  const checkOtp = async () => {
    if (!otpCreated) return;
    setError(null);
    try {
      const res = await playgroundRequest<CheckResult>(project, sandboxKey, "POST", `/v1/verifications/${encodeURIComponent(otpCreated.id)}/check`, {
        code: verifyCode.trim(),
      });
      setVerifyResult(res);
      if (res.valid) toast.success(t("Verification code matched"));
      else toast.error(t("Code rejected"), { description: `${res.status} · ${res.attempts}/${res.max_attempts}` });
    } catch (err) {
      setError(errorText(err));
    }
  };

  const runWebhookTest = async () => {
    if (endpointId === "") return;
    setWebhookError(null);
    try {
      const out = await testWebhook.mutateAsync(endpointId);
      setDelivery(out);
      toast.success(t("Test webhook sent"), { description: out.id });
    } catch (err) {
      setWebhookError(errorText(err));
    }
  };

  const endpointRows = endpoints.data?.data ?? [];

  return (
    <div className="grid gap-5" data-testid="playground">
      <PageHead
        title={t("Playground")}
        sub={t("Run live or sandboxed API calls across Email, SMS, Voice, and OTP while watching events and webhook deliveries arrive.")}
        actions={
          <CurlButton method="POST" path="/v1/emails" body={{ from: "herald@example.com", to: ["you@example.com"], subject: "Test from herald", text: "Hello" }} />
        }
      />

      <section className="mode-bar" aria-label={t("Playground execution mode")}>
        <div className="flex flex-wrap items-center gap-2">
          <span className={`pill t-${sandbox ? "azure" : "or"}`} data-testid="playground-mode">
            <Mark status={sandbox ? "test" : "warn"} label="" />
            {sandbox ? t("Test mode (sandbox key)") : t("Live mode (dashboard session)")}
          </span>
          {invalidKey && <span className="text-sm text-gules-text" role="alert">{t("Test-mode keys start with hk_test_.")}</span>}
        </div>
        <div className="field mode-bar-field">
          <Label htmlFor="playground-key">{t("Test-mode API key (hk_test_..., optional)")}</Label>
          <Input
            id="playground-key"
            type="password"
            autoComplete="off"
            spellCheck={false}
            value={keyInput}
            onChange={(e) => saveKey(e.target.value)}
            placeholder="hk_test_..."
            data-testid="playground-key"
          />
        </div>
        <p className="mode-bar-note">
          {sandbox
            ? t("Sandboxed with your test key: calls never hit a provider, and OTP codes are returned in the response.")
            : t("No test key entered: requests run through your live dashboard session and leave via configured providers.")}
        </p>
      </section>

      <div className="tile-tabs">
        <Tabs
          label={t("Playground channel")}
          idPrefix="playground-channel"
          value={channel}
          onChange={setChannel}
          tabs={[
            { value: "email", label: <><Mail size={16} aria-hidden="true" />{t("Email")}</> },
            { value: "sms", label: <><MessageSquareText size={16} aria-hidden="true" />{t("SMS")}</> },
            { value: "voice", label: <><PhoneCall size={16} aria-hidden="true" />{t("Voice")}</> },
            { value: "otp", label: <><ShieldCheck size={16} aria-hidden="true" />{t("OTP verification")}</> },
          ]}
        />
      </div>

      <div className="grid gap-5 lg:grid-cols-2">
        <div className="grid min-w-0 gap-5">
          <section className="card" role="tabpanel" id={`playground-channel-panel-${channel}`} aria-labelledby={`playground-channel-${channel}`}>
            {channel === "email" && (
              <form className="grid gap-4" onSubmit={submitEmail} data-testid="playground-email-form">
                <div className="card-head"><h2>{t("Send email")}</h2><span className="meta">{sandbox ? t("sandbox") : t("live")}</span></div>
                <div className="field">
                  <Label htmlFor="pg-email-to">{t("To")}</Label>
                  <Input id="pg-email-to" type="email" required value={emailTo} onChange={(e) => setEmailTo(e.target.value)} placeholder={me.data?.user.email ?? "you@example.com"} data-testid="playground-email-to" />
                </div>
                <div className="field">
                  <Label htmlFor="pg-email-from">{t("From address")}</Label>
                  <Input id="pg-email-from" required value={emailFrom} onChange={(e) => setEmailFrom(e.target.value)} placeholder="Acme <billing@mail.example.com>" data-testid="playground-email-from" />
                </div>
                <div className="field">
                  <Label htmlFor="pg-email-subject">{t("Subject")}</Label>
                  <Input id="pg-email-subject" required value={emailSubject} onChange={(e) => setEmailSubject(e.target.value)} maxLength={998} data-testid="playground-email-subject" />
                </div>
                <div className="field">
                  <Label htmlFor="pg-email-text">{t("Plain text")}</Label>
                  <Textarea id="pg-email-text" required rows={3} value={emailText} onChange={(e) => setEmailText(e.target.value)} data-testid="playground-email-text" />
                </div>
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="playground-error">{error}</p>}
                <div>
                  <Button type="submit" disabled={busy} data-testid="playground-submit">
                    <Send className="size-4" /> {busy ? t("Sending…") : sandbox ? t("Send test email") : t("Send live email")}
                  </Button>
                </div>
              </form>
            )}
            {channel === "sms" && (
              <form className="grid gap-4" onSubmit={submitSms} data-testid="playground-sms-form">
                <div className="card-head"><h2>{t("Send SMS")}</h2><span className="meta">{sandbox ? t("sandbox") : t("live")}</span></div>
                {sandbox && (
                  <p className="notice t-or text-sm" role="status">
                    <span className="text">{t("Sandbox SMS messages are not supported by the API yet. Use OTP with the SMS channel for sandboxed codes, or clear the test key to send live through the dashboard session.")}</span>
                  </p>
                )}
                <div className="field">
                  <Label htmlFor="pg-sms-to">{t("To (phone number)")}</Label>
                  <Input id="pg-sms-to" required value={smsTo} onChange={(e) => setSmsTo(e.target.value)} placeholder="+14155550132" inputMode="tel" data-testid="playground-sms-to" />
                </div>
                <div className="field">
                  <Label htmlFor="pg-sms-body">{t("Message")}</Label>
                  <Textarea id="pg-sms-body" required rows={3} value={smsBody} onChange={(e) => setSmsBody(e.target.value)} data-testid="playground-sms-body" />
                </div>
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="playground-error">{error}</p>}
                <div>
                  <Button type="submit" disabled={busy || sandbox} data-testid="playground-submit">
                    <Send className="size-4" /> {busy ? t("Sending…") : t("Send live SMS")}
                  </Button>
                </div>
              </form>
            )}
            {channel === "voice" && (
              <form className="grid gap-4" onSubmit={submitVoice} data-testid="playground-voice-form">
                <div className="card-head"><h2>{t("Place voice call")}</h2><span className="meta">{sandbox ? t("sandbox") : t("live")}</span></div>
                <div className="field">
                  <Label htmlFor="pg-voice-to">{t("To (phone number)")}</Label>
                  <Input id="pg-voice-to" required value={voiceTo} onChange={(e) => setVoiceTo(e.target.value)} placeholder="+14155550132" inputMode="tel" data-testid="playground-voice-to" />
                </div>
                <div className="field">
                  <Label htmlFor="pg-voice-script">{t("Script")}</Label>
                  <Textarea id="pg-voice-script" required rows={3} maxLength={4000} value={voiceScript} onChange={(e) => setVoiceScript(e.target.value)} data-testid="playground-voice-script" />
                </div>
                <div className="flex items-center gap-2 text-sm">
                  <Checkbox id="playground-voice-record" checked={voiceRecord} onCheckedChange={setVoiceRecord} data-testid="playground-voice-record" />
                  <label htmlFor="playground-voice-record" className="cursor-pointer">{t("Record the call")}</label>
                </div>
                {sandbox && <p className="field-help">{t("With a test-mode key the call is recorded with status test and is never dialed, even with no voice sender configured.")}</p>}
                {error && <p className="text-sm text-gules-text" role="alert" data-testid="playground-error">{error}</p>}
                <div>
                  <Button type="submit" disabled={busy} data-testid="playground-submit">
                    <Send className="size-4" /> {busy ? t("Queuing…") : t("Place call")}
                  </Button>
                </div>
              </form>
            )}
            {channel === "otp" && (
              <div className="grid gap-4">
                <div className="card-head"><h2>{t("One-time verification")}</h2><span className="meta">{sandbox ? t("sandbox") : t("live")}</span></div>
                <form className="grid gap-4" onSubmit={submitOtp} data-testid="playground-otp-form">
                  <div className="field">
                    <Label>{t("Channel")}</Label>
                    <Seg
                      label={t("Channel")}
                      value={otpChannel}
                      onChange={setOtpChannel}
                      options={[
                        { value: "email", label: t("Email") },
                        { value: "sms", label: t("SMS") },
                        { value: "voice", label: t("Voice") },
                      ]}
                    />
                  </div>
                  <div className="field">
                    <Label htmlFor="pg-otp-to">{otpChannel === "email" ? t("Recipient email") : t("Phone number (E.164)")}</Label>
                    <Input id="pg-otp-to" required value={otpTo} onChange={(e) => setOtpTo(e.target.value)} placeholder={otpChannel === "email" ? "you@example.com" : "+14155550132"} data-testid="playground-otp-to" />
                  </div>
                  {otpChannel === "email" ? (
                    <div className="field">
                      <Label htmlFor="pg-otp-from">{t("From address")}</Label>
                      <Input id="pg-otp-from" required value={otpFrom} onChange={(e) => setOtpFrom(e.target.value)} placeholder="Auth <auth@mail.example.com>" data-testid="playground-otp-from" />
                    </div>
                  ) : (
                    <div className="field">
                      <Label htmlFor="pg-otp-sender">{t("Sender ID (optional)")}</Label>
                      <Input id="pg-otp-sender" value={otpSender} onChange={(e) => setOtpSender(e.target.value)} placeholder={otpChannel === "sms" ? "smsnd_..." : "vcs_..."} data-testid="playground-otp-sender" />
                    </div>
                  )}
                  <div className="grid gap-3 sm:grid-cols-2">
                    <div className="field">
                      <Label htmlFor="pg-otp-brand">{t("Brand name")}</Label>
                      <Input id="pg-otp-brand" value={otpBrand} onChange={(e) => setOtpBrand(e.target.value)} maxLength={80} data-testid="playground-otp-brand" />
                    </div>
                    <div className="grid grid-cols-3 gap-2">
                      <div className="field">
                        <Label htmlFor="pg-otp-len">{t("Digits")}</Label>
                        <NumberField id="pg-otp-len" min={4} max={8} value={otpLength} onChange={(e) => setOtpLength(e.target.value)} data-testid="playground-otp-length" />
                      </div>
                      <div className="field">
                        <Label htmlFor="pg-otp-ttl">{t("TTL (sec)")}</Label>
                        <NumberField id="pg-otp-ttl" min={60} max={3600} value={otpTtl} onChange={(e) => setOtpTtl(e.target.value)} data-testid="playground-otp-ttl" />
                      </div>
                      <div className="field">
                        <Label htmlFor="pg-otp-max">{t("Max attempts")}</Label>
                        <NumberField id="pg-otp-max" min={1} max={10} value={otpMax} onChange={(e) => setOtpMax(e.target.value)} data-testid="playground-otp-max" />
                      </div>
                    </div>
                  </div>
                  {error && <p className="text-sm text-gules-text" role="alert" data-testid="playground-error">{error}</p>}
                  <div>
                    <Button type="submit" disabled={busy} data-testid="playground-submit">
                      <Send className="size-4" /> {busy ? t("Sending…") : t("Send verification")}
                    </Button>
                  </div>
                </form>

                {otpCreated && (
                  <div className="card card-sunken grid gap-3" data-testid="playground-otp-inspector">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <div className="text-xs text-fg-subtle">{t("Verification")}</div>
                        <div className="font-mono text-xs">{otpCreated.id}</div>
                      </div>
                      <span className="font-mono text-xs text-fg-subtle">{otpCreated.channel} · {otpCreated.to}</span>
                    </div>
                    {otpCreated.test_code && (
                      <div className="flex flex-wrap items-center gap-2 rounded-md border border-border bg-bg px-3 py-2">
                        <span className="text-sm text-fg-muted">{t("Test-mode verification code")}</span>
                        <code className="mono text-lg font-semibold tracking-widest" data-testid="playground-otp-code">{otpCreated.test_code}</code>
                        <Button
                          type="button"
                          variant="secondary"
                          size="sm"
                          onClick={() => {
                            void navigator.clipboard?.writeText(otpCreated.test_code ?? "");
                            toast.success(t("Copied test code"));
                          }}
                        >
                          <Copy className="size-3.5" /> {t("Copy")}
                        </Button>
                      </div>
                    )}
                    <div className="flex flex-wrap items-end gap-2">
                      <div className="field min-w-40 flex-1">
                        <Label htmlFor="pg-otp-verify">{t("Submitted code")}</Label>
                        <Input id="pg-otp-verify" value={verifyCode} onChange={(e) => setVerifyCode(e.target.value)} autoComplete="one-time-code" className="mono num tracking-widest" data-testid="playground-otp-verify-code" />
                      </div>
                      <Button type="button" variant="secondary" onClick={() => void checkOtp()} disabled={verifyCode.trim() === ""} data-testid="playground-otp-check">
                        <ShieldCheck className="size-4" /> {t("Check code")}
                      </Button>
                    </div>
                    {verifyResult && (
                      <div className={`rounded-md border px-3 py-2 text-sm ${verifyResult.valid ? "border-vert/40 text-vert-text" : "border-gules/40 text-gules-text"}`} data-testid="playground-otp-result">
                        <div className="font-medium">{verifyResult.valid ? t("Code accepted") : t("Code rejected")}</div>
                        <div className="mt-1 text-xs num">{t("Status")}: {verifyResult.status} · {t("Attempts")}: {verifyResult.attempts}/{verifyResult.max_attempts} · {t("Remaining")}: {verifyResult.remaining_attempts}</div>
                      </div>
                    )}
                  </div>
                )}
              </div>
            )}
          </section>
          {result && <ResultCard label={result.label} value={result.value} />}
        </div>

        <div className="grid min-w-0 gap-5">
          <section className="card" aria-label={t("Live event stream")} data-testid="playground-timeline">
            <div className="card-head">
              <h2>{t("Live event stream")}</h2>
              <span className="meta inline-flex items-center gap-2">
                <LiveIndicator state={streamState} testId="playground-live" />
                <button type="button" className="link inline-flex min-h-6 items-center text-xs" onClick={() => setEvents([])}>{t("Clear feed")}</button>
              </span>
            </div>
            {events.length === 0 ? (
              <p className="flex items-center gap-2.5 text-sm text-fg-muted">
                <span className="wait-pulse" aria-hidden="true" />
                {t("Waiting for events. Send a message or verification to watch the stream update.")}
              </p>
            ) : (
              <ol className="grid gap-2" data-testid="playground-events">
                {events.map((ev) => {
                  const words = eventWords(ev.type);
                  const route = routeForId(ev.subject_id);
                  return (
                    <li key={ev.id} className="grid min-w-0 gap-1 rounded-md border border-border bg-bg-sunken px-3 py-2 text-xs" data-testid="playground-event-row">
                      <div className="flex flex-wrap items-center gap-2">
                        <Mark status={words.status} label="" />
                        <span className="font-medium text-fg">{words.summary}</span>
                        <span className="mono text-fg-subtle">{ev.type}</span>
                        <span className="ml-auto text-fg-subtle" title={ev.created_at}>{formatRelative(ev.created_at)}</span>
                      </div>
                      <div className="flex flex-wrap gap-x-3 gap-y-1 text-fg-subtle">
                        {route ? (
                          <Link className="link mono" to={`/p/${project}/${route}`}>{ev.subject_id}</Link>
                        ) : (
                          <span className="mono">{ev.subject_type} · {ev.subject_id}</span>
                        )}
                        {ev.detail && <span className="min-w-0 break-words">{ev.detail}</span>}
                      </div>
                    </li>
                  );
                })}
              </ol>
            )}
          </section>

          <section className="card" aria-label={t("Webhook verification")} data-testid="playground-webhook">
            <div className="card-head">
              <h2>{t("Webhook verification")}</h2>
              <span className="meta">{t("send a signed webhook.test event")}</span>
            </div>
            {endpoints.isError ? (
              <p className="text-sm text-gules-text" role="alert">{t("Could not load webhook endpoints.")}</p>
            ) : endpointRows.length === 0 ? (
              <p className="text-sm text-fg-muted">
                {t("No webhook endpoints yet.")}{" "}
                <Link className="link" to={`/p/${project}/webhooks?new=1`}>{t("Add a webhook endpoint")}</Link>
              </p>
            ) : (
              <div className="grid gap-3">
                <div className="field">
                  <Label htmlFor="pg-webhook-endpoint">{t("Webhook endpoint")}</Label>
                  <Select
                    id="pg-webhook-endpoint"
                    className="h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg"
                    value={endpointId}
                    onChange={(e) => setEndpointId(e.target.value)}
                    data-testid="playground-webhook-select"
                  >
                    <option value="">{t("Choose an endpoint")}</option>
                    {endpointRows.map((ep) => (
                      <option key={ep.id} value={ep.id}>{ep.description || ep.url}</option>
                    ))}
                  </Select>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  <Button type="button" variant="secondary" disabled={endpointId === "" || testWebhook.isPending} onClick={() => void runWebhookTest()} data-testid="playground-webhook-test">
                    <Webhook className="size-4" /> {testWebhook.isPending ? t("Sending…") : t("Send test webhook")}
                  </Button>
                  <span className="text-xs text-fg-subtle">{t("Standard Webhooks headers: webhook-id, webhook-timestamp, webhook-signature.")}</span>
                </div>
                {webhookError && <p className="text-sm text-gules-text" role="alert">{webhookError}</p>}
                {delivery && (
                  <div className="grid gap-2 rounded-md border border-border bg-bg-sunken p-3" data-testid="playground-webhook-delivery">
                    <div className="flex flex-wrap items-center gap-2 text-xs">
                      <span className="mono">{delivery.id}</span>
                      <span className={`pill t-${delivery.status === "delivered" ? "vert" : delivery.status === "failed" ? "gules" : "or"}`}>{delivery.status}</span>
                      <span className="text-fg-subtle">{delivery.attempts.length} {t("attempts")}</span>
                    </div>
                    <div className="text-xs text-fg-subtle">{t("Signed request body")}</div>
                    <pre className="code max-h-48 overflow-auto text-xs">{delivery.request_body}</pre>
                    {delivery.attempts.at(-1) && (
                      <div className="text-xs text-fg-subtle">
                        {t("Last attempt")}: {delivery.attempts.at(-1)?.status_code ?? "-"} · {delivery.attempts.at(-1)?.duration_ms} ms
                        {delivery.attempts.at(-1)?.error ? ` · ${delivery.attempts.at(-1)?.error}` : ""}
                      </div>
                    )}
                    {delivery.response_body && <pre className="code max-h-32 overflow-auto text-xs">{delivery.response_body}</pre>}
                  </div>
                )}
              </div>
            )}
          </section>

          <section className="card" aria-label={t("Shortcuts")}>
            <div className="card-head"><h2>{t("Keys")}</h2><span className="meta">{t("keyboard-first")}</span></div>
            <div className="flex flex-wrap items-center gap-x-5 gap-y-2 text-xs text-fg-muted">
              <span className="inline-flex items-center gap-1"><Kbd>Ctrl</Kbd><Kbd>K</Kbd> {t("Command palette")}</span>
              <span className="inline-flex items-center gap-1"><Kbd>?</Kbd> {t("Keyboard shortcuts")}</span>
              <span className="inline-flex items-center gap-1"><Kbd>G</Kbd><Kbd>Z</Kbd> {t("Voice calls")}</span>
            </div>
            <p className="mt-2 text-xs text-fg-subtle">
              <Terminal size={12} className="inline" aria-hidden="true" /> {t("Every action here is a public API call; open Copy as cURL or the API docs to reproduce it.")}
            </p>
          </section>
        </div>
      </div>
      {result && (
        <div className="flex justify-end">
          <CopyButton value={JSON.stringify(result.value, null, 2)} label={t("Copy response")} />
        </div>
      )}
      <span className="sr-only" data-testid="playground-sandbox">{sandbox ? "test" : "live"}</span>
    </div>
  );
}
