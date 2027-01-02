// @herald/sdk — TypeScript client for herald. Types are generated from
// api/openapi.yaml (src/schema.d.ts, see `just sdk-generate`); the client
// below is a thin fetch wrapper over those operations.
import type { components } from "./schema.js";

export type { components };
export {
  verifyWebhookSignature,
  verifyWebhookPQSignature,
  verifyWebhookDualSignature,
  parseWebhookPQPublicKey,
  WEBHOOK_PQ_PUBLIC_KEY_PREFIX,
  WEBHOOK_PQ_CONTEXT,
  type WebhookPQVerifier,
} from "./webhooks.js";
export type SendEmailRequest = components["schemas"]["SendEmailRequest"];
export type SendEmailResponse = components["schemas"]["SendEmailResponse"];
export type Email = components["schemas"]["Email"];
export type EmailSummary = components["schemas"]["EmailSummary"];
export type EmailList = components["schemas"]["EmailList"];
export type Event = components["schemas"]["Event"];
export type Me = components["schemas"]["Me"];
export type InstanceHealth = components["schemas"]["InstanceHealth"];

export class HeraldError extends Error {
  constructor(
    public status: number,
    public code: string,
    message: string,
    public requestId?: string,
  ) {
    super(message);
    this.name = "HeraldError";
  }
}

export interface HeraldOptions {
  baseURL: string;
  apiKey: string;
  /** Project slug sent as Herald-Project on every request. */
  project?: string;
  fetch?: typeof fetch;
}

type Params = Record<string, string>;

export class Herald {
  readonly #base: string;
  readonly #key: string;
  readonly #project: string | undefined;
  readonly #fetch: typeof fetch;

  constructor(opts: HeraldOptions) {
    this.#base = opts.baseURL.replace(/\/$/, "");
    this.#key = opts.apiKey;
    this.#project = opts.project;
    this.#fetch = opts.fetch ?? fetch;
  }

  async #handle<T>(res: Response): Promise<T> {
    const body = (await res.json().catch(() => ({}))) as {
      error?: { code?: string; message?: string; request_id?: string };
    } & T;
    if (!res.ok) {
      throw new HeraldError(
        res.status,
        body.error?.code ?? "unknown",
        body.error?.message ?? res.statusText,
        body.error?.request_id,
      );
    }
    return body;
  }

  async #req<T>(path: string, init: RequestInit = {}): Promise<T> {
    const res = await this.#fetch(`${this.#base}${path}`, {
      ...init,
      headers: {
        authorization: `Bearer ${this.#key}`,
        "content-type": "application/json",
        ...(this.#project ? { "herald-project": this.#project } : {}),
        ...(init.headers as Record<string, string> | undefined),
      },
    });
    return this.#handle<T>(res);
  }

  async #reqBytes(path: string): Promise<Uint8Array> {
    const res = await this.#fetch(`${this.#base}${path}`, {
      headers: {
        authorization: `Bearer ${this.#key}`,
        ...(this.#project ? { "herald-project": this.#project } : {}),
      },
    });
    if (!res.ok) {
      await this.#handle<Record<string, never>>(res).catch((e: unknown) => {
        throw e;
      });
    }
    return new Uint8Array(await res.arrayBuffer());
  }

  #qs(params?: Params): string {
    return params && Object.keys(params).length ? `?${new URLSearchParams(params)}` : "";
  }

  #idem(key?: string): Record<string, string> | undefined {
    return key ? { "idempotency-key": key } : undefined;
  }

  /** Queue an email. Pass idempotencyKey to honor Idempotency-Key on POST /v1/emails. */
  sendEmail(req: SendEmailRequest, opts?: { idempotencyKey?: string }) {
    return this.#req<SendEmailResponse>("/v1/emails", {
      method: "POST",
      body: JSON.stringify(req),
      headers: this.#idem(opts?.idempotencyKey),
    });
  }

  getEmail(id: string) {
    return this.#req<Email>(`/v1/emails/${encodeURIComponent(id)}`);
  }

  listEmails(params?: Params) {
    return this.#req<EmailList>(`/v1/emails${this.#qs(params)}`);
  }

  listEvents(params?: Params) {
    const q = params ? `?${new URLSearchParams(params)}` : "";
    return this.#req<{ data: Event[] }>(`/v1/events${q}`);
  }

  getMe() {
    return this.#req<Me>("/v1/me");
  }

  getInstanceHealth() {
    return this.#req<InstanceHealth>("/v1/instance/health");
  }

  getInstancePosture() {
    return this.#req<components["schemas"]["InstancePosture"]>("/v1/instance/posture");
  }

  // -- Resource groups (same /v1 operations, grouped for discoverability) --

  get emails() {
    return {
      getAttachment: (id: string, index: number) => this.#reqBytes(`/v1/emails/${encodeURIComponent(id)}/attachments/${index}`),
      send: (req: SendEmailRequest, opts?: { idempotencyKey?: string }) => this.sendEmail(req, opts),
      batch: (emails: components["schemas"]["BatchEmailItem"][]) =>
        this.#req<components["schemas"]["BatchSendResponse"]>("/v1/emails/batch", {
          method: "POST",
          body: JSON.stringify({ emails }),
        }),
      get: (id: string) => this.getEmail(id),
      list: (params?: Params) => this.listEmails(params),
      cancel: (id: string) =>
        this.#req<SendEmailResponse>(`/v1/emails/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
      resend: (id: string) =>
        this.#req<SendEmailResponse>(`/v1/emails/${encodeURIComponent(id)}/resend`, { method: "POST" }),
    };
  }

  get inbound() {
    return {
      list: (params?: Params) => this.#req<components["schemas"]["InboundList"]>(`/v1/inbound${this.#qs(params)}`),
      get: (id: string) => this.#req<components["schemas"]["Inbound"]>(`/v1/inbound/${encodeURIComponent(id)}`),
      getRaw: (id: string) => this.#reqBytes(`/v1/inbound/${encodeURIComponent(id)}/raw`),
      getAttachment: (id: string, part: string) =>
        this.#reqBytes(`/v1/inbound/${encodeURIComponent(id)}/attachments/${encodeURIComponent(part)}`),
      reprocess: (id: string) =>
        this.#req<components["schemas"]["InboundSummary"]>(`/v1/inbound/${encodeURIComponent(id)}/reprocess`, {
          method: "POST",
        }),
      listRoutes: () => this.#req<components["schemas"]["InboundRouteList"]>("/v1/inbound-routes"),
      testRoute: (req: components["schemas"]["TestInboundRouteRequest"]) =>
        this.#req<components["schemas"]["TestInboundRouteResult"]>("/v1/inbound-routes/test", {
          method: "POST",
          body: JSON.stringify(req),
        }),
      sources: {
        list: () =>
          this.#req<components["schemas"]["InboundSourceList"]>(`/v1/inbound-sources`),
        get: (id: string) =>
          this.#req<components["schemas"]["InboundSource"]>(`/v1/inbound-sources/${encodeURIComponent(id)}`),
        create: (req: components["schemas"]["CreateInboundSourceRequest"]) =>
          this.#req<components["schemas"]["CreateInboundSourceResponse"]>(`/v1/inbound-sources`, { method: "POST", body: JSON.stringify(req) }),
        update: (id: string, req: components["schemas"]["UpdateInboundSourceRequest"]) =>
          this.#req<components["schemas"]["InboundSource"]>(`/v1/inbound-sources/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(req) }),
        delete: (id: string) =>
          this.#req<Record<string, never>>(`/v1/inbound-sources/${encodeURIComponent(id)}`, { method: "DELETE" }),
        rotateToken: (id: string) =>
          this.#req<components["schemas"]["InboundSourceTokenResponse"]>(`/v1/inbound-sources/${encodeURIComponent(id)}/rotate-token`, { method: "POST" }),
        test: (id: string) =>
          this.#req<components["schemas"]["InboundSourceTestResult"]>(`/v1/inbound-sources/${encodeURIComponent(id)}/test`, { method: "POST" }),
      },
      listAddresses: () => this.#req<components["schemas"]["InboundAddressList"]>("/v1/inbound-addresses"),
      getAddress: (id: string) =>
        this.#req<components["schemas"]["InboundAddress"]>(`/v1/inbound-addresses/${encodeURIComponent(id)}`),
      createAddress: (req: components["schemas"]["CreateInboundAddressRequest"]) =>
        this.#req<components["schemas"]["InboundAddress"]>("/v1/inbound-addresses", {
          method: "POST",
          body: JSON.stringify(req),
        }),
      deleteAddress: (id: string) =>
        this.#req<Record<string, never>>(`/v1/inbound-addresses/${encodeURIComponent(id)}`, { method: "DELETE" }),
    };
  }

  get domains() {
    return {
      list: () => this.#req<components["schemas"]["DomainList"]>("/v1/domains"),
      create: (req: components["schemas"]["CreateDomainRequest"]) =>
        this.#req<components["schemas"]["Domain"]>("/v1/domains", { method: "POST", body: JSON.stringify(req) }),
      update: (id: string, req: components["schemas"]["UpdateDomainRequest"]) =>
        this.#req<components["schemas"]["Domain"]>(`/v1/domains/${encodeURIComponent(id)}`, {
          method: "PATCH",
          body: JSON.stringify(req),
        }),
      delete: (id: string) =>
        this.#req<Record<string, never>>(`/v1/domains/${encodeURIComponent(id)}`, { method: "DELETE" }),
      records: (id: string) =>
        this.#req<components["schemas"]["DomainRecords"]>(`/v1/domains/${encodeURIComponent(id)}/records`),
      verify: (id: string) =>
        this.#req<components["schemas"]["DomainRecords"]>(`/v1/domains/${encodeURIComponent(id)}/verify`, {
          method: "POST",
        }),
      healthHistory: (id: string, params?: Params) =>
        this.#req<components["schemas"]["DomainHealthCheckList"]>(
          `/v1/domains/${encodeURIComponent(id)}/health-history${this.#qs(params)}`,
        ),
    };
  }

  get suppressions() {
    return {
      list: (params?: Params) =>
        this.#req<components["schemas"]["SuppressionList"]>(`/v1/suppressions${this.#qs(params)}`),
      create: (req: components["schemas"]["CreateSuppressionRequest"]) =>
        this.#req<components["schemas"]["Suppression"]>("/v1/suppressions", {
          method: "POST",
          body: JSON.stringify(req),
        }),
      remove: (id: string) =>
        this.#req<Record<string, never>>(`/v1/suppressions/${encodeURIComponent(id)}`, { method: "DELETE" }),
      delete: (id: string) =>
        this.#req<Record<string, never>>(`/v1/suppressions/${encodeURIComponent(id)}`, { method: "DELETE" }),
    };
  }

  get webhooks() {
    return {
      list: () => this.#req<components["schemas"]["WebhookEndpointList"]>("/v1/webhook-endpoints"),
      create: (req: components["schemas"]["CreateWebhookEndpointRequest"]) =>
        this.#req<components["schemas"]["CreateWebhookEndpointResponse"]>("/v1/webhook-endpoints", {
          method: "POST",
          body: JSON.stringify(req),
        }),
      update: (id: string, req: components["schemas"]["UpdateWebhookEndpointRequest"]) =>
        this.#req<components["schemas"]["WebhookEndpoint"]>(`/v1/webhook-endpoints/${encodeURIComponent(id)}`, {
          method: "PATCH",
          body: JSON.stringify(req),
        }),
      rotateSecret: (id: string) =>
        this.#req<components["schemas"]["WebhookEndpointSecretResponse"]>(
          `/v1/webhook-endpoints/${encodeURIComponent(id)}/rotate-secret`,
          { method: "POST" },
        ),
      delete: (id: string) =>
        this.#req<Record<string, never>>(`/v1/webhook-endpoints/${encodeURIComponent(id)}`, { method: "DELETE" }),
      deliveries: (endpointId: string, params?: Params) =>
        this.#req<components["schemas"]["WebhookDeliveryList"]>(
          `/v1/webhook-endpoints/${encodeURIComponent(endpointId)}/deliveries${this.#qs(params)}`,
        ),
      replayDelivery: (id: string) =>
        this.#req<components["schemas"]["WebhookDelivery"]>(
          `/v1/webhook-deliveries/${encodeURIComponent(id)}/replay`,
          { method: "POST" },
        ),
    };
  }

  get templates() {
    return {
      list: () => this.#req<components["schemas"]["TemplateList"]>("/v1/templates"),
      create: (req: components["schemas"]["CreateTemplateRequest"]) =>
        this.#req<components["schemas"]["TemplateSummary"]>("/v1/templates", {
          method: "POST",
          body: JSON.stringify(req),
        }),
      preview: (id: string, req: components["schemas"]["PreviewTemplateRequest"]) =>
        this.#req<components["schemas"]["RenderedTemplate"]>(`/v1/templates/${encodeURIComponent(id)}/preview`, {
          method: "POST",
          body: JSON.stringify(req),
        }),
    };
  }

  get contacts() {
    return {
      list: (params?: Params) => this.#req<components["schemas"]["ContactList"]>(`/v1/contacts${this.#qs(params)}`),
      create: (req: components["schemas"]["CreateContactRequest"]) =>
        this.#req<components["schemas"]["Contact"]>("/v1/contacts", { method: "POST", body: JSON.stringify(req) }),
      delete: (id: string) =>
        this.#req<Record<string, never>>(`/v1/contacts/${encodeURIComponent(id)}`, { method: "DELETE" }),
    };
  }

  get broadcasts() {
    return {
      list: () => this.#req<components["schemas"]["BroadcastList"]>("/v1/broadcasts"),
      get: (id: string) => this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}`),
      create: (req: components["schemas"]["CreateBroadcastRequest"]) =>
        this.#req<components["schemas"]["Broadcast"]>("/v1/broadcasts", { method: "POST", body: JSON.stringify(req) }),
      /** Changes a broadcast that has not started; null clears an optional field. */
      update: (id: string, req: components["schemas"]["UpdateBroadcastRequest"]) =>
        this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(req) }),
      /** Who it would reach and every campaign check. Sends nothing. */
      preflight: (id: string) =>
        this.#req<components["schemas"]["BroadcastPreflight"]>(`/v1/broadcasts/${encodeURIComponent(id)}/preflight`),
      insights: (id: string) =>
        this.#req<components["schemas"]["BroadcastInsights"]>(`/v1/broadcasts/${encodeURIComponent(id)}/insights`),
      /** Sends the rendered broadcast to these addresses only. */
      test: (id: string, to: string[]) =>
        this.#req<components["schemas"]["TestBroadcastResult"]>(`/v1/broadcasts/${encodeURIComponent(id)}/test`, { method: "POST", body: JSON.stringify({ to }) }),
      start: (id: string) =>
        this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}/start`, { method: "POST", body: "{}" }),
      pause: (id: string) =>
        this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}/pause`, { method: "POST", body: "{}" }),
      resume: (id: string) =>
        this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}/resume`, { method: "POST", body: "{}" }),
      cancel: (id: string) =>
        this.#req<components["schemas"]["Broadcast"]>(`/v1/broadcasts/${encodeURIComponent(id)}/cancel`, { method: "POST", body: "{}" }),
    };
  }

  get settings() {
    return {
      getRetention: () =>
        this.#req<components["schemas"]["RetentionSettings"]>("/v1/settings/retention"),
      updateRetention: (req: components["schemas"]["RetentionSettingsUpdate"]) =>
        this.#req<components["schemas"]["RetentionSettings"]>("/v1/settings/retention", { method: "PATCH", body: JSON.stringify(req) }),
      getAlertThresholds: () =>
        this.#req<components["schemas"]["AlertThresholds"]>("/v1/settings/alert-thresholds"),
      updateAlertThresholds: (req: components["schemas"]["AlertThresholdsUpdate"]) =>
        this.#req<components["schemas"]["AlertThresholds"]>("/v1/settings/alert-thresholds", { method: "PATCH", body: JSON.stringify(req) }),
      getCampaigns: () => this.#req<components["schemas"]["CampaignSettings"]>("/v1/settings/campaigns"),
      updateCampaigns: (req: components["schemas"]["CampaignSettingsUpdate"]) =>
        this.#req<components["schemas"]["CampaignSettings"]>("/v1/settings/campaigns", { method: "PATCH", body: JSON.stringify(req) }),
      getUsageLimits: () => this.#req<components["schemas"]["UsageLimits"]>("/v1/settings/usage-limits"),
      updateUsageLimits: (req: components["schemas"]["UsageLimitsUpdate"]) =>
        this.#req<components["schemas"]["UsageLimits"]>("/v1/settings/usage-limits", { method: "PATCH", body: JSON.stringify(req) }),
    };
  }

  get stats() {
    return (params?: Params) => this.#req<components["schemas"]["Stats"]>(`/v1/stats${this.#qs(params)}`);
  }

  search(q: string) {
    return this.#req<components["schemas"]["SearchResults"]>(`/v1/search?${new URLSearchParams({ q })}`);
  }

  get auditLog() {
    return (params?: Params) => this.#req<components["schemas"]["AuditLogList"]>(`/v1/audit-log${this.#qs(params)}`);
  }

  get providers() {
    return {
      list: () => this.#req<components["schemas"]["ProviderList"]>("/v1/providers"),
    };
  }

  get sms() {
    return {
      send: (req: components["schemas"]["SendSMSRequest"], opts?: { idempotencyKey?: string }) =>
        this.#req<components["schemas"]["SMSMessage"]>("/v1/sms/messages", {
          method: "POST",
          body: JSON.stringify(req),
          headers: this.#idem(opts?.idempotencyKey),
        }),
      list: (params?: Params) => this.#req<components["schemas"]["SMSMessageList"]>(`/v1/sms/messages${this.#qs(params)}`),
      listInbound: (params?: Params) =>
        this.#req<components["schemas"]["SMSInboundList"]>(`/v1/sms/inbound${this.#qs(params)}`),
      batch: (req: components["schemas"]["BatchSMSRequest"]) =>
        this.#req<components["schemas"]["SMSBatchResponse"]>("/v1/sms/batch", { method: "POST", body: JSON.stringify(req) }),
      lookup: (req: components["schemas"]["SMSLookupRequest"]) =>
        this.#req<components["schemas"]["SMSLookupResult"]>("/v1/sms/lookup", { method: "POST", body: JSON.stringify(req) }),
      templates: {
        list: () => this.#req<components["schemas"]["SMSTemplateList"]>("/v1/sms/templates"),
        create: (req: components["schemas"]["CreateSMSTemplateRequest"]) =>
          this.#req<components["schemas"]["SMSTemplate"]>("/v1/sms/templates", { method: "POST", body: JSON.stringify(req) }),
        get: (id: string) => this.#req<components["schemas"]["SMSTemplate"]>(`/v1/sms/templates/${encodeURIComponent(id)}`),
        update: (id: string, req: components["schemas"]["UpdateSMSTemplateRequest"]) =>
          this.#req<components["schemas"]["SMSTemplate"]>(`/v1/sms/templates/${encodeURIComponent(id)}`, { method: "PATCH", body: JSON.stringify(req) }),
        remove: (id: string) =>
          this.#req<void>(`/v1/sms/templates/${encodeURIComponent(id)}`, { method: "DELETE" }),
        versions: (id: string) =>
          this.#req<components["schemas"]["SMSTemplateVersionList"]>(`/v1/sms/templates/${encodeURIComponent(id)}/versions`),
        preview: (id: string, req: components["schemas"]["PreviewSMSTemplateRequest"]) =>
          this.#req<components["schemas"]["PreviewSMSTemplateResult"]>(`/v1/sms/templates/${encodeURIComponent(id)}/preview`, { method: "POST", body: JSON.stringify(req) }),
      },
      broadcasts: {
        list: () => this.#req<components["schemas"]["SMSBroadcastList"]>("/v1/sms/broadcasts"),
        create: (req: components["schemas"]["CreateSMSBroadcastRequest"]) =>
          this.#req<components["schemas"]["SMSBroadcast"]>("/v1/sms/broadcasts", { method: "POST", body: JSON.stringify(req) }),
        get: (id: string) => this.#req<components["schemas"]["SMSBroadcastDetail"]>(`/v1/sms/broadcasts/${encodeURIComponent(id)}`),
        send: (id: string) => this.#req<components["schemas"]["SMSBroadcastDetail"]>(`/v1/sms/broadcasts/${encodeURIComponent(id)}/send`, { method: "POST" }),
        cancel: (id: string) =>
          this.#req<components["schemas"]["SMSBroadcast"]>(`/v1/sms/broadcasts/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
        remove: (id: string) => this.#req<void>(`/v1/sms/broadcasts/${encodeURIComponent(id)}`, { method: "DELETE" }),
      },
    };
  }

  get push() {
    return {
      send: (req: components["schemas"]["SendPushRequest"], opts?: { idempotencyKey?: string }) =>
        this.#req<components["schemas"]["PushMessage"]>("/v1/push/messages", {
          method: "POST",
          body: JSON.stringify(req),
          headers: this.#idem(opts?.idempotencyKey),
        }),
      list: (params?: Params) => this.#req<components["schemas"]["PushMessageList"]>(`/v1/push/messages${this.#qs(params)}`),
    };
  }

  get verifications() {
    return {
      create: (req: components["schemas"]["CreateVerificationRequest"], opts?: { idempotencyKey?: string }) =>
        this.#req<components["schemas"]["Verification"]>("/v1/verifications", {
          method: "POST",
          body: JSON.stringify(req),
          headers: this.#idem(opts?.idempotencyKey),
        }),
      list: (params?: Params) => this.#req<components["schemas"]["VerificationList"]>(`/v1/verifications${this.#qs(params)}`),
      get: (id: string) => this.#req<components["schemas"]["Verification"]>(`/v1/verifications/${encodeURIComponent(id)}`),
      check: (id: string, code: string) =>
        this.#req<components["schemas"]["CheckVerificationResult"]>(`/v1/verifications/${encodeURIComponent(id)}/check`, {
          method: "POST",
          body: JSON.stringify({ code }),
        }),
      cancel: (id: string) =>
        this.#req<components["schemas"]["Verification"]>(`/v1/verifications/${encodeURIComponent(id)}/cancel`, {
          method: "POST",
        }),
    };
  }

  get voice() {
    return {
      senders: {
        list: () => this.#req<components["schemas"]["VoiceSenderList"]>("/v1/voice/senders"),
        create: (req: components["schemas"]["CreateVoiceSenderRequest"]) =>
          this.#req<components["schemas"]["VoiceSender"]>("/v1/voice/senders", {
            method: "POST",
            body: JSON.stringify(req),
          }),
        get: (id: string) => this.#req<components["schemas"]["VoiceSender"]>(`/v1/voice/senders/${encodeURIComponent(id)}`),
        update: (id: string, req: components["schemas"]["UpdateVoiceSenderRequest"]) =>
          this.#req<components["schemas"]["VoiceSender"]>(`/v1/voice/senders/${encodeURIComponent(id)}`, {
            method: "PATCH",
            body: JSON.stringify(req),
          }),
        remove: (id: string) =>
          this.#req<Record<string, never>>(`/v1/voice/senders/${encodeURIComponent(id)}`, { method: "DELETE" }),
      },
      calls: {
        create: (req: components["schemas"]["CreateVoiceCallRequest"], opts?: { idempotencyKey?: string }) =>
          this.#req<components["schemas"]["VoiceCall"]>("/v1/voice/calls", {
            method: "POST",
            body: JSON.stringify(req),
            headers: this.#idem(opts?.idempotencyKey),
          }),
        list: (params?: Params) =>
          this.#req<components["schemas"]["VoiceCallList"]>(`/v1/voice/calls${this.#qs(params)}`),
        get: (id: string) => this.#req<components["schemas"]["VoiceCall"]>(`/v1/voice/calls/${encodeURIComponent(id)}`),
        cancel: (id: string) =>
          this.#req<components["schemas"]["VoiceCall"]>(`/v1/voice/calls/${encodeURIComponent(id)}/cancel`, {
            method: "POST",
          }),
        recording: (id: string) => this.#reqBytes(`/v1/voice/calls/${encodeURIComponent(id)}/recording`),
      },
      inbound: {
        list: (params?: Params) =>
          this.#req<components["schemas"]["VoiceInboundCallList"]>(`/v1/voice/inbound${this.#qs(params)}`),
        get: (id: string) =>
          this.#req<components["schemas"]["VoiceInboundCall"]>(`/v1/voice/inbound/${encodeURIComponent(id)}`),
      },
    };
  }

  get securitySettings() {
    return {
      get: () => this.#req<components["schemas"]["SecuritySettings"]>("/v1/settings/security"),
      update: (req: components["schemas"]["SecuritySettingsUpdate"]) =>
        this.#req<components["schemas"]["SecuritySettings"]>("/v1/settings/security", {
          method: "PATCH",
          body: JSON.stringify(req),
        }),
    };
  }

  get instanceSettings() {
    return {
      list: () => this.#req<components["schemas"]["InstanceSettingsSnapshot"]>("/v1/settings/instance"),
      update: (key: string, value: string, dryRun?: boolean) =>
        this.#req<components["schemas"]["InstanceSettingsUpdateResult"]>("/v1/settings/instance", {
          method: "PATCH",
          body: JSON.stringify({ values: Object.fromEntries([[key, value]]), ...(dryRun ? { dry_run: true } : {}) }),
        }),
    };
  }

  markSMSConversationRead(number: string) {
    return this.#req<{ peer_number: string; unread_count: number; updated: number }>(
      `/v1/sms/conversations/${encodeURIComponent(number)}/read`,
      { method: "POST", body: JSON.stringify({}) },
    );
  }
}
