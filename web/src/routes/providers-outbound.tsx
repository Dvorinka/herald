import { SmartProviderPaste, type DetectedProvider } from "@/components/smart-connect";
import { Select } from "@/components/ui/select";
import { useState, type FormEvent } from "react";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCreateProvider, useDeleteProvider, useUpdateProvider } from "@/api/queries/providers";
import { CopyButton } from "@/components/brand/copy-button";
import { Seg } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { t, useLocale } from "@/lib/i18n";

import { errText, Field, portOf, selectClass } from "./providers-shared";

export type Provider = Schemas["Provider"];
export type ProviderType = Schemas["ProviderType"];
export type ProviderSecurity = "starttls" | "tls" | "none";

export interface ProviderForm {
  name: string;
  type: ProviderType;
  region: string;
  accessKeyId: string;
  secretAccessKey: string;
  serverToken: string;
  messageStream: string;
  apiKey: string;
  signingKey: string;
  domain: string;
  projectId: string;
  webhookUsername: string;
  webhookPassword: string;
  apiToken: string;
  accountId: string;
  accessToken: string;
  userId: string;
  accessKey: string;
  senderAddress: string;
  publicKey: string;
  host: string;
  port: string;
  security: ProviderSecurity;
  username: string;
  password: string;
  helo: string;
}

export const emptyProviderForm: ProviderForm = {
  name: "", type: "ses", region: "", accessKeyId: "", secretAccessKey: "",
  serverToken: "", messageStream: "", apiKey: "", signingKey: "", domain: "", projectId: "", webhookUsername: "", publicKey: "", webhookPassword: "", apiToken: "", accountId: "", accessToken: "", userId: "", accessKey: "", senderAddress: "",
  host: "", port: "587", security: "starttls", username: "", password: "", helo: "",
};

/** One-line routing summary: the SES region, the Postmark API, or the SMTP host, port and security. */
export function routingSummary(p: Provider): string {
  if (p.type === "ses") return p.region ?? "SES";
  if (p.type === "sesv2") return p.region ? `SESv2 (${p.region})` : "SESv2";
  if (p.type === "postmark") return p.host ? `Postmark API (${p.host})` : "Postmark API";
  if (p.type === "mailgun") return p.host ? `Mailgun API (${p.host})` : "Mailgun API";
  if (p.type === "brevo") return p.host ? `Brevo API (${p.host})` : "Brevo API";
  if (p.type === "sparkpost") return p.host ? `SparkPost API (${p.host})` : "SparkPost API";
  if (p.type === "scaleway") return p.host ? `Scaleway TEM (${p.host})` : "Scaleway TEM";
  if (p.type === "mailjet") return p.host ? `Mailjet API (${p.host})` : "Mailjet API";
  if (p.type === "gmail") return p.host ? `Gmail API (${p.host})` : "Gmail API";
  if (p.type === "msgraph") return p.host ? `Microsoft Graph (${p.host})` : "Microsoft Graph";
  if (p.type === "mailersend") return p.host ? `MailerSend API (${p.host})` : "MailerSend API";
  if (p.type === "cloudflare") return p.host ? `Cloudflare Email Service (${p.host})` : "Cloudflare Email Service";
  if (p.type === "resend") return p.host ? `Resend API (${p.host})` : "Resend API";
  if (p.type === "sendgrid") return p.host ? `SendGrid API (${p.host})` : "SendGrid API";
  if (p.type === "direct") return p.helo ? `Direct (${p.helo})` : "Direct delivery";
  if (p.type === "acs") return p.host ?? "Azure Communication Services";
  return `${p.host ?? "?"}:${p.port ?? 587} (${p.security ?? "starttls"})`;
}

/** Create payload: routing fields trimmed, empty optional credentials omitted, secrets sent as typed. */
export function createProviderBody(f: ProviderForm): Schemas["CreateProviderRequest"] {
  const name = f.name.trim();
  if (f.type === "ses" || f.type === "sesv2") {
    // SAFETY: port/security are required by the generated type but ignored for ses by the API.
    return { name, type: f.type, region: f.region.trim(), access_key_id: f.accessKeyId, secret_access_key: f.secretAccessKey, port: 587, security: "starttls", ...(f.type === "sesv2" && f.host.trim() !== "" ? { host: f.host.trim() } : {}) };
  }
  if (f.type === "sendgrid") {
    // SAFETY: port/security are required by the generated type but ignored for sendgrid by the API.
    return {
      name, type: "sendgrid", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.publicKey !== "" ? { public_key: f.publicKey } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "postmark") {
    // SAFETY: port/security are required by the generated type but ignored for postmark by the API.
    return {
      name, type: "postmark", server_token: f.serverToken, port: 587, security: "starttls",
      ...(f.messageStream.trim() !== "" ? { message_stream: f.messageStream.trim() } : {}),
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "mailgun") {
    // SAFETY: port/security are required by the generated type but ignored for mailgun by the API.
    return {
      name, type: "mailgun", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.signingKey !== "" ? { signing_key: f.signingKey } : {}),
      ...(f.domain.trim() !== "" ? { domain: f.domain.trim() } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "brevo") {
    // SAFETY: port/security are required by the generated type but ignored for brevo by the API.
    return {
      name, type: "brevo", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
if (f.type === "sparkpost") {
    // SAFETY: port/security are required by the generated type but ignored for sparkpost by the API.
    return {
      name, type: "sparkpost", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "gmail" || f.type === "msgraph") {
    // SAFETY: port/security are required by the generated type but ignored for gmail/msgraph by the API.
    return {
      name, type: f.type, access_token: f.accessToken, port: 587, security: "starttls",
      ...(f.userId.trim() !== "" ? { user_id: f.userId.trim() } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "mailersend") {
    // SAFETY: port/security are required by the generated type but ignored for mailersend by the API.
    return {
      name, type: "mailersend", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "acs") {
    // SAFETY: port/security are required by the generated type but ignored for acs by the API.
    return {
      name, type: "acs", access_key: f.accessKey, host: f.host.trim(), port: 587, security: "starttls",
      ...(f.senderAddress.trim() !== "" ? { sender_address: f.senderAddress.trim() } : {}),
    };
  }
  if (f.type === "mailjet") {
    // SAFETY: port/security are required by the generated type but ignored for mailjet by the API.
    return {
      name, type: "mailjet", api_key: f.apiKey, signing_key: f.signingKey, port: 587, security: "starttls",
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "scaleway") {
    // SAFETY: port/security are required by the generated type but ignored for scaleway by the API.
    return {
      name, type: "scaleway", api_key: f.apiKey, project_id: f.projectId.trim(), port: 587, security: "starttls",
      ...(f.region.trim() !== "" ? { region: f.region.trim() } : {}),
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "cloudflare") {
    // SAFETY: port/security are required by the generated type but ignored for cloudflare by the API.
    return {
      name, type: "cloudflare", api_token: f.apiToken, account_id: f.accountId.trim(), port: 587, security: "starttls",
      ...(f.webhookUsername !== "" && f.webhookPassword !== "" ? { webhook_username: f.webhookUsername, webhook_password: f.webhookPassword } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "resend") {
    // SAFETY: port/security are required by the generated type but ignored for resend by the API.
    return {
      name, type: "resend", api_key: f.apiKey, port: 587, security: "starttls",
      ...(f.signingKey !== "" ? { signing_key: f.signingKey } : {}),
      ...(f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    };
  }
  if (f.type === "direct") {
    // SAFETY: port/security are required by the generated type but ignored for direct by the API.
    return { name, type: "direct", port: 587, security: "starttls", ...(f.helo.trim() !== "" ? { helo: f.helo.trim() } : {}) };
  }
  return {
    name, type: "smtp", host: f.host.trim(), port: portOf(f.port) ?? 587, security: f.security,
    ...(f.username !== "" ? { username: f.username } : {}),
    ...(f.password !== "" ? { password: f.password } : {}),
    ...(f.helo.trim() !== "" ? { helo: f.helo.trim() } : {}),
  };
}

/** Partial update payload: only changed fields; blank credential fields mean keep the stored ones. */
export function updateProviderBody(p: Provider, f: ProviderForm): Schemas["UpdateProviderRequest"] {
  const out: Schemas["UpdateProviderRequest"] = {};
  if (f.name.trim() !== "" && f.name.trim() !== p.name) out.name = f.name.trim();
  if (p.type === "ses" || p.type === "sesv2") {
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
    if (f.region.trim() !== "" && f.region.trim() !== (p.region ?? "")) out.region = f.region.trim();
    if (f.accessKeyId !== "") out.access_key_id = f.accessKeyId;
    if (f.secretAccessKey !== "") out.secret_access_key = f.secretAccessKey;
  } else if (p.type === "sendgrid") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.publicKey !== "") out.public_key = f.publicKey;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "postmark") {
    if (f.serverToken !== "") out.server_token = f.serverToken;
    if (f.messageStream.trim() !== "") out.message_stream = f.messageStream.trim();
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "mailgun") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.signingKey !== "") out.signing_key = f.signingKey;
    if (f.domain.trim() !== "") out.domain = f.domain.trim();
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "brevo") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();} else if (p.type === "sparkpost") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "gmail" || p.type === "msgraph") {
    if (f.accessToken !== "") out.access_token = f.accessToken;
    if (f.userId.trim() !== "") out.user_id = f.userId.trim();
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "mailersend") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "acs") {
    if (f.accessKey !== "") out.access_key = f.accessKey;
    if (f.senderAddress.trim() !== "") out.sender_address = f.senderAddress.trim();
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "mailjet") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.signingKey !== "") out.signing_key = f.signingKey;
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "scaleway") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.projectId.trim() !== "") out.project_id = f.projectId.trim();
    if (f.region.trim() !== "" && f.region.trim() !== (p.region ?? "")) out.region = f.region.trim();
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "cloudflare") {
    if (f.apiToken !== "") out.api_token = f.apiToken;
    if (f.accountId.trim() !== "") out.account_id = f.accountId.trim();
    if (f.webhookUsername !== "") out.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") out.webhook_password = f.webhookPassword;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "resend") {
    if (f.apiKey !== "") out.api_key = f.apiKey;
    if (f.signingKey !== "") out.signing_key = f.signingKey;
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
  } else if (p.type === "direct") {
    if (f.helo.trim() !== "" && f.helo.trim() !== (p.helo ?? "")) out.helo = f.helo.trim();
  } else {
    if (f.host.trim() !== "" && f.host.trim() !== (p.host ?? "")) out.host = f.host.trim();
    const port = portOf(f.port);
    if (port !== undefined && port !== p.port) out.port = port;
    if (f.security !== p.security) out.security = f.security;
    if (f.helo.trim() !== "" && f.helo.trim() !== (p.helo ?? "")) out.helo = f.helo.trim();
    if (f.username !== "") out.username = f.username;
    if (f.password !== "") out.password = f.password;
  }
  return out;
}

export function formFromProvider(p: Provider): ProviderForm {
  return {
    ...emptyProviderForm,
    name: p.name,
    type: p.type,
    region: p.region ?? "",
    host: p.host ?? "",
    port: String(p.port ?? 587),
    security: p.security ?? "starttls",
    helo: p.helo ?? "",
  };
}


export function ProviderDialog({ provider, open, onClose }: { provider: Provider | null; open: boolean; onClose: () => void }) {
  useLocale();
  const create = useCreateProvider();
  const update = useUpdateProvider();
  const editing = provider !== null;
  const [form, setForm] = useState<ProviderForm>(() => (provider ? formFromProvider(provider) : emptyProviderForm));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<ProviderForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (provider) {
        const body = updateProviderBody(provider, form);
        if (Object.keys(body).length === 0) {
          toast(t("No changes to save"));
          onClose();
          return;
        }
        const saved = await update.mutateAsync({ id: provider.id, body });
        toast.success(t("Provider updated"), { description: `${saved.name} - ${routingSummary(saved)}` });
      } else {
        const saved = await create.mutateAsync(createProviderBody(form));
        toast.success(t("Provider created"), { description: `${saved.name} - ${routingSummary(saved)}` });
      }
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };

  const canSubmit = !pending && form.name.trim() !== "" && (editing || (form.type === "ses" || form.type === "sesv2"
    ? form.region.trim() !== "" && form.accessKeyId.trim() !== "" && form.secretAccessKey.trim() !== ""
    : form.type === "postmark"
      ? form.serverToken.trim() !== ""
      : form.type === "scaleway"
        ? form.apiKey.trim() !== "" && form.projectId.trim() !== ""
        : form.type === "mailjet"
        ? form.apiKey.trim() !== "" && form.signingKey.trim() !== ""
        : form.type === "mailgun" || form.type === "brevo" || form.type === "sparkpost" || form.type === "mailersend" || form.type === "sendgrid" || form.type === "resend"
        ? form.apiKey.trim() !== ""
        : form.type === "gmail" || form.type === "msgraph"
        ? form.accessToken.trim() !== ""
        : form.type === "acs"
        ? form.accessKey.trim() !== "" && form.host.trim() !== ""
        : form.type === "cloudflare"
        ? form.apiToken.trim() !== "" && form.accountId.trim() !== ""
        : form.type === "direct"
          ? true
          : form.host.trim() !== "" && portOf(form.port) !== undefined));

  const credHelp = editing ? t("Leave blank to keep the stored credentials.") : undefined;

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="max-h-[85vh] overflow-y-auto gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="provider-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit {name}", { name: provider?.name ?? "" }) : t("Add a provider")}</DialogTitle>
          <DialogDescription>
            {t("Credentials are encrypted with the instance key and write-only: herald never returns them after this.")}
          </DialogDescription>
        </DialogHeader>
        <form id="provider-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          {!editing && (
            <SmartProviderPaste
              onDetected={(d: DetectedProvider) => {
                if (d.kind === "smtp") {
                  set({ type: "smtp", host: d.host, port: d.port, username: d.username, password: d.password, security: d.security });
                } else {
                  set({ type: d.kind, apiKey: d.apiKey });
                }
              }}
            />
          )}
          <Field id="provider-name" label={t("Name")}>
            <Input id="provider-name" required maxLength={120} value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Amazon SES (eu-west-1)" data-testid="provider-name" />
          </Field>
          {editing ? (
            <p className="text-sm text-fg-muted">{t("Type ")}<b>{provider.type.toUpperCase()}</b>{t(" - a provider's type cannot be changed; create a new provider instead.")}</p>
          ) : (
            <div className="field">
              <span className="field-label">{t("Type")}</span>
              <Seg wrap label={t("Provider type")} value={form.type} onChange={(type) => set({ type })} options={[
                { value: "ses", label: "SES" },
                { value: "sesv2", label: "SESv2" },
                { value: "smtp", label: "SMTP" },
                { value: "direct", label: t("Direct delivery") },
                { value: "cloudflare", label: "Cloudflare" },
                { value: "resend", label: "Resend" },
                { value: "postmark", label: "Postmark" },
                { value: "mailgun", label: "Mailgun" },
                { value: "sendgrid", label: "SendGrid" },
                { value: "brevo", label: "Brevo" },
                { value: "mailjet", label: "Mailjet" },
                { value: "sparkpost", label: "SparkPost" },
                { value: "scaleway", label: "Scaleway" },
                { value: "mailersend", label: "MailerSend" },
                { value: "gmail", label: "Gmail API" },
                { value: "msgraph", label: "Microsoft Graph" },
                { value: "acs", label: "Azure Communication Services" },
              ]} />
            </div>
          )}
          {form.type === "ses" || form.type === "sesv2" ? (
            <>
              <Field id="provider-region" label={t("Region")}>
                <Input id="provider-region" required={!editing} maxLength={64} value={form.region} onChange={(e) => set({ region: e.target.value })} placeholder="eu-west-1" data-testid="provider-region" />
              </Field>
              <Field id="provider-access-key-id" label={t("Access key ID")} help={credHelp}>
                <Input id="provider-access-key-id" required={!editing} autoComplete="off" value={form.accessKeyId} onChange={(e) => set({ accessKeyId: e.target.value })} data-testid="provider-access-key-id" />
              </Field>
              <Field id="provider-secret-access-key" label={t("Secret access key")} help={credHelp}>
                <Input id="provider-secret-access-key" type="password" required={!editing} autoComplete="new-password" value={form.secretAccessKey} onChange={(e) => set({ secretAccessKey: e.target.value })} data-testid="provider-secret-access-key" />
              </Field>
              {form.type === "sesv2" ? (
                <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses the regional SES endpoint.")}>
                  <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://email.eu-west-1.amazonaws.com" data-testid="provider-host" />
                </Field>
              ) : null}
            </>
          ) : form.type === "sendgrid" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.sendgrid.com. Set a test fake here when needed.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.sendgrid.com" data-testid="provider-host" />
              </Field>
              <Field id="provider-public-key" label={t("Event Webhook public key (optional)")} help={editing ? credHelp : t("When set, SendGrid event webhooks must carry a valid ECDSA signature.")}>
                <Input id="provider-public-key" type="password" autoComplete="new-password" value={form.publicKey} onChange={(e) => set({ publicKey: e.target.value })} data-testid="provider-public-key" />
              </Field>
            </>
          ) : form.type === "postmark" ? (
            <>
              <Field id="provider-server-token" label={t("Server token")} help={credHelp}>
                <Input id="provider-server-token" type="password" required={!editing} autoComplete="new-password" value={form.serverToken} onChange={(e) => set({ serverToken: e.target.value })} data-testid="provider-server-token" />
              </Field>
              <Field id="provider-message-stream" label={t("Message stream (optional)")} help={t("Blank uses Postmark's default outbound stream.")}>
                <Input id="provider-message-stream" maxLength={128} value={form.messageStream} onChange={(e) => set({ messageStream: e.target.value })} placeholder="outbound" data-testid="provider-message-stream" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.postmarkapp.com. Set an EU endpoint here when needed.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.eu.postmarkapp.com" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the Postmark event webhook.")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : form.type === "mailgun" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-domain" label={t("Sending domain (optional)")} help={t("Blank derives the Mailgun domain from the sender address.")}>
                <Input id="provider-domain" maxLength={253} value={form.domain} onChange={(e) => set({ domain: e.target.value })} placeholder="mg.example.com" data-testid="provider-domain" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.mailgun.net. Set an EU endpoint here when needed.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.eu.mailgun.net" data-testid="provider-host" />
              </Field>
              <Field id="provider-signing-key" label={t("Webhook signing key (optional)")} help={editing ? credHelp : t("When set, Mailgun event webhooks must carry a valid signature.")}>
                <Input id="provider-signing-key" type="password" autoComplete="new-password" value={form.signingKey} onChange={(e) => set({ signingKey: e.target.value })} data-testid="provider-signing-key" />
              </Field>
            </>
          ) : form.type === "resend" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.resend.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.resend.com" data-testid="provider-host" />
              </Field>
              <Field id="provider-signing-key" label={t("Webhook signing key (optional)")} help={editing ? credHelp : t("When set, Resend event webhooks must carry a valid Svix signature.")}>
                <Input id="provider-signing-key" type="password" autoComplete="new-password" value={form.signingKey} onChange={(e) => set({ signingKey: e.target.value })} data-testid="provider-signing-key" />
              </Field>
            </>
          ) : form.type === "brevo" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.brevo.com/v3.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.brevo.com/v3" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the Brevo event webhook.")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : form.type === "mailjet" ? (
            <>
              <Field id="provider-api-key" label={t("Public key (API key)")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-signing-key" label={t("Secret key")} help={credHelp}>
                <Input id="provider-signing-key" type="password" required={!editing} autoComplete="new-password" value={form.signingKey} onChange={(e) => set({ signingKey: e.target.value })} data-testid="provider-signing-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.mailjet.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.mailjet.com/v3.1" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the Mailjet event webhook.")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : form.type === "sparkpost" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.sparkpost.com/api/v1.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.sparkpost.com/api/v1" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the SparkPost event webhook.")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : form.type === "gmail" || form.type === "msgraph" ? (
            <>
              <Field id="provider-access-token" label={t("Access token")} help={credHelp}>
                <Input id="provider-access-token" type="password" required={!editing} autoComplete="new-password" value={form.accessToken} onChange={(e) => set({ accessToken: e.target.value })} data-testid="provider-access-token" />
              </Field>
              <Field id="provider-user-id" label={t("Mailbox / user ID (optional)")} help={t("Blank sends as the authorized user (me). Graph accepts a user id or UPN.")}>
                <Input id="provider-user-id" maxLength={253} value={form.userId} onChange={(e) => set({ userId: e.target.value })} placeholder="me" data-testid="provider-user-id" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={form.type === "gmail" ? t("Blank uses gmail.googleapis.com.") : t("Blank uses graph.microsoft.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder={form.type === "gmail" ? "https://gmail.googleapis.com" : "https://graph.microsoft.com"} data-testid="provider-host" />
              </Field>
            </>
          ) : form.type === "mailersend" ? (
            <>
              <Field id="provider-api-key" label={t("API key")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.mailersend.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.mailersend.com" data-testid="provider-host" />
              </Field>
            </>
          ) : form.type === "acs" ? (
            <>
              <Field id="provider-access-key" label={t("Access key")} help={credHelp}>
                <Input id="provider-access-key" type="password" required={!editing} autoComplete="new-password" value={form.accessKey} onChange={(e) => set({ accessKey: e.target.value })} data-testid="provider-access-key" />
              </Field>
              <Field id="provider-host" label={t("Resource endpoint")} help={t("The Azure Communication Services resource endpoint, e.g. https://<resource>.communication.azure.com.")}>
                <Input id="provider-host" required={!editing} maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://<resource>.communication.azure.com" data-testid="provider-host" />
              </Field>
              <Field id="provider-sender-address" label={t("Sender address (optional)")} help={t("Blank derives the verified ACS sender from the message From header.")}>
                <Input id="provider-sender-address" maxLength={320} value={form.senderAddress} onChange={(e) => set({ senderAddress: e.target.value })} data-testid="provider-sender-address" />
              </Field>
            </>
          ) : form.type === "cloudflare" ? (
            <>
              <Field id="provider-api-token" label={t("API token")} help={credHelp}>
                <Input id="provider-api-token" type="password" required={!editing} autoComplete="new-password" value={form.apiToken} onChange={(e) => set({ apiToken: e.target.value })} data-testid="provider-api-token" />
              </Field>
              <Field id="provider-account-id" label={t("Account ID")} help={editing ? credHelp : t("The Cloudflare account the token belongs to.")}>
                <Input id="provider-account-id" required={!editing} maxLength={128} value={form.accountId} onChange={(e) => set({ accountId: e.target.value })} data-testid="provider-account-id" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.cloudflare.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.cloudflare.com/client/v4" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the Cloudflare event webhook.")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : form.type === "direct" ? (
            <>
              <p className="text-sm text-fg-muted">{t("Direct delivery resolves each recipient domain's MX and delivers from this instance; no credentials are needed.")}</p>
              <Field id="provider-helo" label={t("HELO name (optional)")} help={t("Blank uses HERALD_DIRECT_HELO.")}>
                <Input id="provider-helo" maxLength={255} value={form.helo} onChange={(e) => set({ helo: e.target.value })} placeholder="mail.example.com" data-testid="provider-helo" />
              </Field>
            </>
          ) : form.type === "scaleway" ? (
            <>
              <Field id="provider-api-key" label={t("Secret key (IAM)")} help={credHelp}>
                <Input id="provider-api-key" type="password" required={!editing} autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="provider-api-key" />
              </Field>
              <Field id="provider-project-id" label={t("Project ID")} help={credHelp}>
                <Input id="provider-project-id" required={!editing} maxLength={128} value={form.projectId} onChange={(e) => set({ projectId: e.target.value })} data-testid="provider-project-id" />
              </Field>
              <Field id="provider-region" label={t("Region (optional)")} help={t("Blank uses fr-par, the TEM region.")}>
                <Input id="provider-region" maxLength={64} value={form.region} onChange={(e) => set({ region: e.target.value })} placeholder="fr-par" data-testid="provider-region" />
              </Field>
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.scaleway.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.scaleway.com/transactional-email/v1alpha1" data-testid="provider-host" />
              </Field>
              <Field id="provider-webhook-username" label={t("Webhook username (optional)")} help={editing ? credHelp : t("Set both fields to require HTTP Basic Auth on the Scaleway TEM event webhook (via Scaleway Topics).")}>
                <Input id="provider-webhook-username" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="provider-webhook-username" />
              </Field>
              <Field id="provider-webhook-password" label={t("Webhook password (optional)")} help={credHelp}>
                <Input id="provider-webhook-password" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="provider-webhook-password" />
              </Field>
            </>
          ) : (
            <>
              <Field id="provider-host" label={t("SMTP host")}>
                <Input id="provider-host" required={!editing} maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="smtp.example.net" data-testid="provider-host" />
              </Field>
              <div className="grid grid-cols-2 gap-4">
                <Field id="provider-port" label={t("Port")}>
                  <Input id="provider-port" inputMode="numeric" value={form.port} onChange={(e) => set({ port: e.target.value })} data-testid="provider-port" />
                </Field>
                <Field id="provider-security" label={t("Security")}>
                  <Select id="provider-security" className={selectClass} value={form.security} onChange={(e) => { const v = e.target.value; if (v === "starttls" || v === "tls" || v === "none") set({ security: v }); }} data-testid="provider-security">
                    <option value="starttls">STARTTLS</option>
                    <option value="tls">TLS</option>
                    <option value="none">{t("None")}</option>
                  </Select>
                </Field>
              </div>
              <Field id="provider-username" label={t("Username (optional)")} help={editing ? credHelp : undefined}>
                <Input id="provider-username" autoComplete="off" value={form.username} onChange={(e) => set({ username: e.target.value })} data-testid="provider-username" />
              </Field>
              <Field id="provider-password" label={t("Password (optional)")} help={credHelp}>
                <Input id="provider-password" type="password" autoComplete="new-password" value={form.password} onChange={(e) => set({ password: e.target.value })} data-testid="provider-password" />
              </Field>
              <Field id="provider-helo" label={t("HELO name (optional)")}>
                <Input id="provider-helo" maxLength={255} value={form.helo} onChange={(e) => set({ helo: e.target.value })} placeholder="mail.example.com" data-testid="provider-helo" />
              </Field>
            </>
          )}
          {form.type === "ses" || form.type === "sesv2" ? (
            <div className="field rounded-md border border-border bg-bg-subtle p-3">
              <span className="field-label">{t("Feedback SNS webhook URL")}</span>
              <div className="flex items-center gap-2">
                <code className="block min-w-0 flex-1 truncate font-mono text-xs">{`${typeof window !== "undefined" ? window.location.origin : ""}/feedback/ses`}</code>
                <CopyButton value={`${typeof window !== "undefined" ? window.location.origin : ""}/feedback/ses`} label={t("Copy feedback URL")} />
              </div>
              <p className="field-help">{t("Set HERALD_SES_SNS_TOPIC_ARN on the server, then subscribe this HTTPS URL to that topic for SES delivery events.")}</p>
            </div>
          ) : provider && ["postmark", "mailgun", "sendgrid", "brevo", "resend", "mailjet", "sparkpost", "cloudflare", "scaleway"].includes(provider.type) ? (
            <div className="field rounded-md border border-border bg-bg-subtle p-3">
              <span className="field-label">{t("Delivery feedback webhook URL")}</span>
              <div className="flex items-center gap-2">
                <code className="block min-w-0 flex-1 truncate font-mono text-xs">{`${typeof window !== "undefined" ? window.location.origin : ""}/v1/providers/${provider.type}/webhook/${provider.id}`}</code>
                <CopyButton value={`${typeof window !== "undefined" ? window.location.origin : ""}/v1/providers/${provider.type}/webhook/${provider.id}`} label={t("Copy webhook URL")} />
              </div>
            </div>
          ) : null}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="provider-form" disabled={!canSubmit} data-testid={editing ? "save-provider-submit" : "create-provider-submit"}>
            {pending ? t("Saving") : editing ? t("Save changes") : t("Add provider")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function DeleteProviderDialog({ provider, usedBy, onClose }: { provider: Provider | null; usedBy: string[]; onClose: () => void }) {
  useLocale();
  const del = useDeleteProvider();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!provider) return;
    setError(null);
    try {
      await del.mutateAsync(provider.id);
      toast.success(t("Provider deleted"), { description: provider.name });
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };
  return (
    <Dialog open={provider !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-provider-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: provider?.name ?? "" })}</DialogTitle>
          <DialogDescription>
            {usedBy.length > 0
              ? t("Still selected by {domains}. Change the domain's provider selection first, or herald refuses the delete.", { domains: usedBy.join(", ") })
              : t("No domain selects this provider. Deleting removes its stored credentials for good.")}
          </DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-provider">
            {del.isPending ? t("Deleting") : t("Delete provider")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

