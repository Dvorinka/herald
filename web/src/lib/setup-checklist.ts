import type { Schemas } from "@/api/client";

export interface SetupStep {
  key: "domain" | "api-key" | "webhook" | "inbound";
  title: string;
  detail: string;
  done: boolean;
  to?: string;
  go?: string;
}

export interface SetupInputs {
  domains: Schemas["Domain"][] | undefined;
  /** `null` when the list could not be read (it needs the admin scope): the step is omitted. */
  apiKeys: Schemas["ApiKey"][] | null | undefined;
  endpoints: Schemas["WebhookEndpoint"][] | undefined;
  inboundReceived: number | undefined;
}

/**
 * The Overview setup checklist (ui.md 3.1/3.2, flow 4.1 step 6): what an
 * operator still has to do after "Finish later", derived from the lists the
 * API already serves. Null while any input is still loading.
 */
export function setupSteps(project: string, input: SetupInputs): SetupStep[] | null {
  const { domains, apiKeys, endpoints, inboundReceived } = input;
  if (!domains || !endpoints || inboundReceived === undefined || apiKeys === undefined) return null;

  const steps: SetupStep[] = [];
  const sending = domains.filter((d) => d.sending);
  const verified = sending.find((d) => d.status === "verified");
  const [firstSending] = sending;
  if (verified) {
    steps.push({ key: "domain", title: "Verify a sending domain", detail: `${verified.name} is verified and ready to send.`, done: true });
  } else if (firstSending) {
    const missing = firstSending.records_required - firstSending.records_found;
    steps.push({
      key: "domain",
      title: "Verify a sending domain",
      detail: `${firstSending.name} is waiting on ${missing} DNS ${missing === 1 ? "record" : "records"}.`,
      done: false,
      to: `/p/${project}/domains/${firstSending.id}`,
      go: "Check DNS",
    });
  } else {
    steps.push({
      key: "domain",
      title: "Verify a sending domain",
      detail: "herald sends from a domain you own once its DNS records are in place.",
      done: false,
      to: `/p/${project}/setup`,
      go: "Add a domain",
    });
  }

  if (apiKeys !== null) {
    const active = apiKeys.filter((k) => !k.revoked_at);
    steps.push(
      active.length > 0
        ? { key: "api-key", title: "Create an API key", detail: `${active.length} active ${active.length === 1 ? "key authenticates" : "keys authenticate"} your app.`, done: true }
        : { key: "api-key", title: "Create an API key", detail: "Keys authenticate your app. Use the narrowest scopes that work.", done: false, to: `/p/${project}/api-keys`, go: "Create key" },
    );
  }

  steps.push(
    endpoints.length > 0
      ? { key: "webhook", title: "Add a webhook endpoint", detail: `${endpoints.length} ${endpoints.length === 1 ? "endpoint pushes" : "endpoints push"} events to your app as they happen.`, done: true }
      : { key: "webhook", title: "Add a webhook endpoint", detail: "Get events pushed to your app as they happen.", done: false, to: `/p/${project}/webhooks`, go: "Add an endpoint" },
  );

  steps.push(
    inboundReceived > 0
      ? { key: "inbound", title: "Receive your first inbound message", detail: "Mail is landing in this project.", done: true }
      : { key: "inbound", title: "Receive your first inbound message", detail: "Push mail to herald with a key that has the inbound scope.", done: false, to: `/p/${project}/inbound`, go: "See inbound" },
  );

  return steps;
}
