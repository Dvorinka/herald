import { Pencil, PlugZap, Plus, RotateCw, Trash2 } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { toast } from "sonner";

import { ApiError, type Schemas } from "@/api/client";
import {
  useCreateDirectWarmupSchedule,
  useCreateInboundSource,
  useCreateProvider,
  useDeleteDirectWarmupSchedule,
  useDeleteInboundSource,
  useDeleteProvider,
  useDirectWarmupSchedules,
  useDomains,
  useInboundSources,
  useProviderHealth,
  useProviders,
  useRotateInboundSourceToken,
  useTestProviderConnection,
  useUpdateDirectWarmupSchedule,
  useUpdateInboundSource,
  useUpdateProvider,
} from "@/api/queries";
import { Mark } from "@/components/brand/marks";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { statusOf } from "@/lib/status";
import { useProject } from "@/lib/project";

type Provider = Schemas["Provider"];
type ProviderType = Schemas["ProviderType"];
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

const portOf = (s: string): number | undefined => {
  const n = Number(s);
  return Number.isInteger(n) && n >= 1 && n <= 65535 ? n : undefined;
};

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

type InboundSource = Schemas["InboundSource"];
type InboundSourceType = Schemas["InboundSourceType"];

export interface InboundSourceForm {
  name: string;
  type: InboundSourceType;
  domainId: string;
  enabled: boolean;
  host: string;
  port: string;
  username: string;
  password: string;
  folder: string;
  moveToFolder: string;
  deleteAfter: boolean;
  apiKey: string;
  signingSecret: string;
  accessToken: string;
  mailboxId: string;
  accountId: string;
  mapperJSON: string;
}

export const emptyInboundSourceForm: InboundSourceForm = {
  name: "", type: "push", domainId: "", enabled: true,
  host: "", port: "", username: "", password: "", folder: "", moveToFolder: "", deleteAfter: false, apiKey: "", signingSecret: "", accessToken: "", mailboxId: "", accountId: "", mapperJSON: "",
};

/** One-line routing summary: a push source's token prefix, or host:port for the configured transports. */
export function inboundSummary(src: InboundSource): string {
  if (src.type === "push") return src.token_prefix ? t("Push token {prefix}...", { prefix: src.token_prefix }) : t("Push token");
  if (!src.host) return t("No host set");
  return src.port ? `${src.host}:${src.port}` : src.host;
}

function inboundCreds(f: InboundSourceForm): Schemas["InboundSourceCredentials"] | undefined {
  const creds: Schemas["InboundSourceCredentials"] = {};
  if (f.type === "provider") {
    if (f.apiKey !== "") creds.api_key = f.apiKey;
    if (f.signingSecret !== "") creds.signing_secret = f.signingSecret;
  } else if (f.type === "webhook") {
    if (f.mapperJSON.trim() !== "") creds.mapper_json = f.mapperJSON;
  } else if (f.type === "graph" || f.type === "gmail") {
    if (f.accessToken !== "") creds.access_token = f.accessToken;
  } else if (f.type === "imap") {
    if (f.password !== "") creds.password = f.password;
    if (f.folder.trim() !== "") creds.folder = f.folder.trim();
    if (f.moveToFolder.trim() !== "") creds.move_to_folder = f.moveToFolder.trim();
    if (f.deleteAfter) creds.delete_after = true;
  } else if (f.type === "jmap") {
    if (f.accessToken !== "") creds.access_token = f.accessToken;
    if (f.password !== "") creds.password = f.password;
    if (f.mailboxId.trim() !== "") creds.mailbox_id = f.mailboxId.trim();
    if (f.accountId.trim() !== "") creds.account_id = f.accountId.trim();
  } else if (f.password !== "") {
    creds.password = f.password;
  }
  return Object.keys(creds).length > 0 ? creds : undefined;
}

/** Create payload: push sources carry no routing or credentials (herald generates their token). */
export function createInboundSourceBody(f: InboundSourceForm): Schemas["CreateInboundSourceRequest"] {
  const port = portOf(f.port);
  const creds = f.type === "push" ? undefined : inboundCreds(f);
  return {
    name: f.name.trim(),
    type: f.type,
    enabled: f.enabled,
    ...(f.domainId !== "" ? { domain_id: f.domainId } : {}),
    ...(f.type !== "push" && f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    ...(f.type !== "push" && port !== undefined ? { port } : {}),
    ...(f.type !== "push" && f.username.trim() !== "" ? { username: f.username.trim() } : {}),
    ...(creds ? { credentials: creds } : {}),
  };
}

/** Partial update payload: only changed fields; blank credential fields mean keep the stored ones. */
export function updateInboundSourceBody(src: InboundSource, f: InboundSourceForm): Schemas["UpdateInboundSourceRequest"] {
  const out: Schemas["UpdateInboundSourceRequest"] = {};
  if (f.name.trim() !== "" && f.name.trim() !== src.name) out.name = f.name.trim();
  if (f.domainId !== (src.domain_id ?? "")) out.domain_id = f.domainId;
  if (f.enabled !== src.enabled) out.enabled = f.enabled;
  if (src.type !== "push") {
    if (f.host.trim() !== (src.host ?? "")) out.host = f.host.trim();
    const port = portOf(f.port);
    if (port !== undefined && port !== src.port) out.port = port;
    if (f.username.trim() !== (src.username ?? "")) out.username = f.username.trim();
    const creds = inboundCreds({ ...f, type: src.type });
    if (creds) out.credentials = creds;
  }
  return out;
}

export function formFromInboundSource(src: InboundSource): InboundSourceForm {
  return {
    ...emptyInboundSourceForm,
    name: src.name,
    type: src.type,
    domainId: src.domain_id ?? "",
    enabled: src.enabled,
    host: src.host ?? "",
    port: src.port ? String(src.port) : "",
    username: src.username ?? "",
  };
}

function errText(err: unknown): string {
  return err instanceof ApiError ? `${err.message} (${err.code})` : t("The request failed.");
}

function Field({ id, label, help, children }: { id: string; label: string; help?: string; children: ReactNode }) {
  return (
    <div className="field">
      <Label htmlFor={id}>{label}</Label>
      {children}
      {help && <p className="field-help">{help}</p>}
    </div>
  );
}

const selectClass = "h-10 w-full rounded-md border border-border-strong bg-bg px-3 text-md text-fg outline-none focus-visible:border-fg disabled:opacity-50";

function ProviderDialog({ provider, open, onClose }: { provider: Provider | null; open: boolean; onClose: () => void }) {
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
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="provider-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit {name}", { name: provider?.name ?? "" }) : t("Add a provider")}</DialogTitle>
          <DialogDescription>
            {t("Credentials are encrypted with the instance key and write-only: herald never returns them after this.")}
          </DialogDescription>
        </DialogHeader>
        <form id="provider-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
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
              <Field id="provider-host" label={t("API base URL (optional)")} help={t("Blank uses api.brevo.com.")}>
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.sparkpost.com/api/v1" data-testid="provider-host" />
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
                <Input id="provider-host" maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder="https://api.sparkpost.com/v3" data-testid="provider-host" />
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
                  <select id="provider-security" className={selectClass} value={form.security} onChange={(e) => { const v = e.target.value; if (v === "starttls" || v === "tls" || v === "none") set({ security: v }); }} data-testid="provider-security">
                    <option value="starttls">STARTTLS</option>
                    <option value="tls">TLS</option>
                    <option value="none">{t("None")}</option>
                  </select>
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

function DeleteProviderDialog({ provider, usedBy, onClose }: { provider: Provider | null; usedBy: string[]; onClose: () => void }) {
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

function InboundTokenDialog({ token, title, sourceId, onClose }: { token: string; title: string; sourceId: string; onClose: () => void }) {
  useLocale();
  return (
    <Dialog open onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="inbound-token-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{title}</DialogTitle>
          <DialogDescription>
            {t("Shown once. Store it in the pusher now - herald keeps only its hash, and this token is the only credential the push endpoint accepts for this source.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <code className="block rounded-md border border-border bg-bg-subtle px-3 py-2 font-mono text-sm break-all select-all" data-testid="inbound-token-value">{token}</code>
          <p className="text-sm text-fg-muted">
            {t("Push raw mail to ")}<code className="font-mono">POST /v1/inbound-sources/{sourceId}/push</code> {t("with")}{" "}
            <code className="font-mono">Authorization: Bearer ins_...</code>.
          </p>
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button
            variant="secondary"
            onClick={() => {
              void navigator.clipboard.writeText(token);
              toast.success(t("Token copied"));
            }}
          >
            {t("Copy token")}
          </Button>
          <Button onClick={onClose} data-testid="inbound-token-done">{t("Done")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function InboundSourceDialog({
  source,
  domains,
  open,
  onClose,
  onToken,
}: {
  source: InboundSource | null;
  domains: Schemas["Domain"][];
  open: boolean;
  onClose: () => void;
  onToken: (token: string, source: InboundSource) => void;
}) {
  useLocale();
  const create = useCreateInboundSource();
  const update = useUpdateInboundSource();
  const editing = source !== null;
  const [form, setForm] = useState<InboundSourceForm>(() => (source ? formFromInboundSource(source) : emptyInboundSourceForm));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<InboundSourceForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;
  const type = source?.type ?? form.type;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError(null);
    try {
      if (source) {
        const body = updateInboundSourceBody(source, form);
        if (Object.keys(body).length === 0) {
          toast(t("No changes to save"));
          onClose();
          return;
        }
        const saved = await update.mutateAsync({ id: source.id, body });
        toast.success(t("Inbound source updated"), { description: `${saved.name} - ${inboundSummary(saved)}` });
      } else {
        const saved = await create.mutateAsync(createInboundSourceBody(form));
        if (saved.token) {
          onToken(saved.token, saved);
        } else {
          toast.success(t("Inbound source created"), { description: `${saved.name} - ${inboundSummary(saved)}` });
        }
      }
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };

  const canSubmit = !pending && form.name.trim() !== "" && ((type !== "imap" && type !== "jmap") || form.host.trim() !== "") && (form.port.trim() === "" || portOf(form.port) !== undefined);
  const credHelp = editing ? t("Leave blank to keep the stored credentials. Filling any field replaces the stored set.") : undefined;

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="inbound-source-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit {name}", { name: source?.name ?? "" }) : t("Add an inbound source")}</DialogTitle>
          <DialogDescription>
            {t("Credentials are encrypted with the instance key and write-only: herald never returns them after this.")}
          </DialogDescription>
        </DialogHeader>
        <form id="inbound-source-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <Field id="inbound-source-name" label={t("Name")}>
            <Input id="inbound-source-name" required maxLength={120} value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Cloudflare Worker push" data-testid="inbound-source-name" />
          </Field>
          {editing ? (
            <p className="text-sm text-fg-muted">{t("Type ")}<b>{source.type.toUpperCase()}</b>{t(" - a source's type cannot be changed; create a new source instead.")}</p>
          ) : (
            <div className="field">
              <span className="field-label">{t("Type")}</span>
              <Seg
                label={t("Inbound source type")}
                value={form.type}
                onChange={(next) => set({ type: next })}
                options={[
                  { value: "push", label: "Push" },
                  { value: "smtp", label: "SMTP" },
                  { value: "provider", label: t("Provider") },
                  { value: "imap", label: "IMAP" },
                  { value: "jmap", label: "JMAP" },
                  { value: "graph", label: "Microsoft Graph" },
                  { value: "gmail", label: "Gmail API" },
                  { value: "webhook", label: "Webhook mapper" },
                ]}
              />
            </div>
          )}
          <div className="grid grid-cols-2 gap-4">
            <Field id="inbound-source-domain" label={t("Domain (optional)")}>
              <select id="inbound-source-domain" className={selectClass} value={form.domainId} onChange={(e) => set({ domainId: e.target.value })} data-testid="inbound-source-domain">
                <option value="">{t("Whole project")}</option>
                {domains.map((d) => (
                  <option key={d.id} value={d.id}>{d.name}</option>
                ))}
              </select>
            </Field>
            <Field id="inbound-source-enabled" label={t("State")}>
              <select id="inbound-source-enabled" className={selectClass} value={form.enabled ? "enabled" : "disabled"} onChange={(e) => set({ enabled: e.target.value === "enabled" })} data-testid="inbound-source-enabled">
                <option value="enabled">{t("Enabled")}</option>
                <option value="disabled">{t("Disabled")}</option>
              </select>
            </Field>
          </div>
          {type === "push" ? (
            <p className="text-sm text-fg-muted">
              {t("Push sources post raw mail to herald's HTTP endpoint. Herald generates a token for this source and shows it once, when the source is created.")}
            </p>
          ) : (
            <>
              <Field id="inbound-source-host" label={type === "imap" || type === "jmap" ? t("Host") : t("Host (optional)")} help={type === "imap" ? t("An IMAP source polls this mailbox host.") : type === "jmap" ? t("A JMAP source needs its server base URL over HTTPS.") : undefined}>
                <Input id="inbound-source-host" required={type === "imap" || type === "jmap"} maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder={type === "jmap" ? "https://mail.example.com" : type === "graph" ? "https://graph.microsoft.com" : type === "gmail" ? "https://gmail.googleapis.com" : "imap.example.net"} data-testid="inbound-source-host" />
              </Field>
              <div className="grid grid-cols-2 gap-4">
                {type !== "jmap" && type !== "graph" && type !== "gmail" && (
                  <Field id="inbound-source-port" label={t("Port (optional)")}>
                    <Input id="inbound-source-port" inputMode="numeric" value={form.port} onChange={(e) => set({ port: e.target.value })} data-testid="inbound-source-port" />
                  </Field>
                )}
                <Field id="inbound-source-username" label={t("Username (optional)")}>
                  <Input id="inbound-source-username" autoComplete="off" value={form.username} onChange={(e) => set({ username: e.target.value })} data-testid="inbound-source-username" />
                </Field>
              </div>
              {type === "imap" && (
                <>
                  <div className="grid grid-cols-2 gap-4">
                    <Field id="inbound-source-folder" label={t("Folder (optional)")} help={t("Blank polls the INBOX.")}>
                      <Input id="inbound-source-folder" maxLength={512} value={form.folder} onChange={(e) => set({ folder: e.target.value })} placeholder="INBOX" data-testid="inbound-source-folder" />
                    </Field>
                    <Field id="inbound-source-move-to" label={t("Move stored mail to (optional)")}>
                      <Input id="inbound-source-move-to" maxLength={512} value={form.moveToFolder} onChange={(e) => set({ moveToFolder: e.target.value })} placeholder="Archive" data-testid="inbound-source-move-to" />
                    </Field>
                  </div>
                  <label className="flex items-center gap-2 text-sm">
                    <input type="checkbox" className="size-4 accent-current" checked={form.deleteAfter} onChange={(e) => set({ deleteAfter: e.target.checked })} data-testid="inbound-source-delete-after" />
                    {t("Delete messages after storing them")}
                  </label>
                </>
              )}
              {type === "webhook" && (
                <div className="field">
                  <Label htmlFor="inbound-source-mapper">{t("Field mapping (JSON)")}</Label>
                  <Textarea id="inbound-source-mapper" value={form.mapperJSON} onChange={(e) => set({ mapperJSON: e.target.value })} rows={5} className="font-mono text-xs" placeholder={'{"from":"sender","to":"recipients","subject":"title","text":"body"}'} data-testid="inbound-source-mapper" aria-describedby="inbound-source-mapper-hint" />
                  <p id="inbound-source-mapper-hint" className="field-help">{t("Dotted field paths into the posted JSON: raw, or from+to plus optional cc, subject, text, html, message_id, headers.")}</p>
                </div>
              )}
              {type === "jmap" || type === "graph" || type === "gmail" ? (
                <>
                  <Field id="inbound-source-access-token" label={t("Access token")} help={credHelp}>
                    <Input id="inbound-source-access-token" type="password" autoComplete="new-password" value={form.accessToken} onChange={(e) => set({ accessToken: e.target.value })} data-testid="inbound-source-access-token" />
                  </Field>
                  {type === "jmap" && (
                    <Field id="inbound-source-password" label={t("Password (Basic auth alternative)")} help={credHelp}>
                      <Input id="inbound-source-password" type="password" autoComplete="new-password" value={form.password} onChange={(e) => set({ password: e.target.value })} data-testid="inbound-source-password" />
                    </Field>
                  )}
                  {type === "jmap" && (
                  <div className="grid grid-cols-2 gap-4">
                    <Field id="inbound-source-mailbox-id" label={t("Mailbox ID (optional)")} help={t("Blank syncs the whole account.")}>
                      <Input id="inbound-source-mailbox-id" maxLength={253} value={form.mailboxId} onChange={(e) => set({ mailboxId: e.target.value })} data-testid="inbound-source-mailbox-id" />
                    </Field>
                    <Field id="inbound-source-account-id" label={t("Account ID (optional)")}>
                      <Input id="inbound-source-account-id" maxLength={253} value={form.accountId} onChange={(e) => set({ accountId: e.target.value })} data-testid="inbound-source-account-id" />
                    </Field>
                  </div>
                  )}
                </>
              ) : type === "provider" ? (
                <>
                  <Field id="inbound-source-api-key" label={t("API key")} help={credHelp}>
                    <Input id="inbound-source-api-key" type="password" autoComplete="new-password" value={form.apiKey} onChange={(e) => set({ apiKey: e.target.value })} data-testid="inbound-source-api-key" />
                  </Field>
                  <Field id="inbound-source-signing-secret" label={t("Signing secret")} help={credHelp}>
                    <Input id="inbound-source-signing-secret" type="password" autoComplete="new-password" value={form.signingSecret} onChange={(e) => set({ signingSecret: e.target.value })} data-testid="inbound-source-signing-secret" />
                  </Field>
                </>
              ) : (
                <Field id="inbound-source-password" label={t("Password")} help={credHelp}>
                  <Input id="inbound-source-password" type="password" autoComplete="new-password" value={form.password} onChange={(e) => set({ password: e.target.value })} data-testid="inbound-source-password" />
                </Field>
              )}
            </>
          )}
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="inbound-source-form" disabled={!canSubmit} data-testid={editing ? "save-inbound-source-submit" : "create-inbound-source-submit"}>
            {pending ? t("Saving") : editing ? t("Save changes") : t("Add source")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteInboundSourceDialog({ source, onClose }: { source: InboundSource | null; onClose: () => void }) {
  useLocale();
  const del = useDeleteInboundSource();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!source) return;
    setError(null);
    try {
      await del.mutateAsync(source.id);
      toast.success(t("Inbound source deleted"), { description: source.name });
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };
  return (
    <Dialog open={source !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-inbound-source-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {name}", { name: source?.name ?? "" })}</DialogTitle>
          <DialogDescription>
            {source?.type === "push"
              ? t("Deleting revokes this source's push token at once. Messages it already delivered stay stored.")
              : t("Deleting removes the source and its stored credentials. Messages it already delivered stay stored.")}
          </DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-inbound-source">
            {del.isPending ? t("Deleting") : t("Delete source")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function InboundSourcesTab({
  domains,
  creating,
  onCloseCreating,
}: {
  domains: Schemas["Domain"][];
  creating: boolean;
  onCloseCreating: () => void;
}) {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const { id } = useParams();
  const sources = useInboundSources();
  const rotate = useRotateInboundSourceToken();
  const [creatingLocal, setCreatingLocal] = useState(false);
  const [editing, setEditing] = useState<InboundSource | null>(null);
  const [deleting, setDeleting] = useState<InboundSource | null>(null);
  const [tokenDialog, setTokenDialog] = useState<{ token: string; title: string; sourceId: string } | null>(null);
  const [dismissedId, setDismissedId] = useState<string | null>(null);

  const list = sources.data?.data ?? [];
  const domainName = (src: InboundSource) => domains.find((d) => d.id === src.domain_id)?.name;
  const onToken = (token: string, src: InboundSource) => setTokenDialog({ token, title: t("{name} token", { name: src.name }), sourceId: src.id });

  const onRotate = async (src: InboundSource) => {
    try {
      const r = await rotate.mutateAsync(src.id);
      setTokenDialog({ token: r.token, title: t("{name} token rotated", { name: src.name }), sourceId: src.id });
    } catch (err) {
      toast.error(t("Token rotation failed"), { description: errText(err) });
    }
  };

  // A src_ id from the palette lands here with its edit dialog open.
  const deepLinked = id && dismissedId !== id ? list.find((s) => s.id === id) : undefined;
  const activeEditing = editing ?? deepLinked ?? null;
  const closeEditing = () => {
    setEditing(null);
    if (id) {
      setDismissedId(id);
      void navigate(`/p/${project}/providers?tab=inbound`, { replace: true });
    }
  };

  const closeCreating = () => {
    setCreatingLocal(false);
    onCloseCreating();
  };

  if (sources.isError) return <ErrorState error={sources.error} retry={() => void sources.refetch()} />;
  if (!sources.data) return <Loading rows={4} />;

  return (
    <>
      {list.length === 0 ? (
        <Empty title={t("No inbound sources yet")} action={<Button onClick={() => setCreatingLocal(true)}><Plus />{t("Add inbound source")}</Button>}>
          {t("A push source gives one pusher its own token and endpoint; SMTP, provider and IMAP sources hold the encrypted configuration their transports use to deliver mail into this project.")}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="inbound-sources-heading">
          <div className="section-head">
            <h2 id="inbound-sources-heading">{t("Inbound sources")}</h2>
            <span className="meta">{tn(list.length, "{count} configured")}</span>
          </div>
          <table className="table table-stack" aria-label={t("Inbound sources")} data-testid="inbound-sources-table">
            <colgroup>
              <col />
              <col style={{ width: 90 }} />
              <col style={{ width: 150 }} />
              <col style={{ width: 190 }} />
              <col style={{ width: 100 }} />
              <col style={{ width: 250 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Source")}</th>
                <th scope="col">{t("Type")}</th>
                <th scope="col" data-sm="hide">{t("Domain")}</th>
                <th scope="col" data-sm="hide">{t("Routing")}</th>
                <th scope="col" data-sm="hide">{t("Credentials")}</th>
                <th scope="col" className="num" data-sm="end"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((src) => (
                <tr key={src.id} data-testid="inbound-source-row">
                  <td>
                    <div className="two">
                      <span>{src.name}</span>
                      <span className="s mono" title={src.id}>{src.id}</span>
                    </div>
                  </td>
                  <td>
                    <div className="two">
                      <span className="tag">{src.type.toUpperCase()}</span>
                      {!src.enabled && <span className="s subtle">{t("Disabled")}</span>}
                    </div>
                  </td>
                  <td data-sm="hide">{domainName(src) ?? <span className="subtle">{t("Whole project")}</span>}</td>
                  <td data-sm="hide">
                    <div className="two">
                      <span className="mono subtle">{inboundSummary(src)}</span>
                      <span className="s subtle">{src.last_used_at ? t("Used {when}", { when: formatRelative(src.last_used_at) }) : t("Never used")}</span>
                    </div>
                  </td>
                  <td data-sm="hide">{src.type === "push" ? <span className="subtle">{t("Token")}</span> : src.credentials_set ? <span className="tag">{t("Set")}</span> : <span className="subtle">{t("Not set")}</span>}</td>
                  <td className="num" data-sm="end">
                    <span className="flex justify-end gap-2">
                      {src.type === "push" && (
                        <Button variant="secondary" size="sm" onClick={() => void onRotate(src)} aria-label={t("Rotate token for {name}", { name: src.name })} title={t("Rotate token - the old token stops working at once")} data-testid={`rotate-${src.id}`}><RotateCw />{t("Rotate")}</Button>
                      )}
                      <Button variant="secondary" size="sm" onClick={() => setEditing(src)} data-testid={`edit-${src.id}`}><Pencil />{t("Edit")}</Button>
                      <Button variant="danger" size="sm" onClick={() => setDeleting(src)} data-testid={`delete-${src.id}`}><Trash2 />{t("Delete")}</Button>
                    </span>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("A push source receives raw mail at ")}<code className="font-mono">POST /v1/inbound-sources/{"{id}"}/push</code>{t(" with its token as a bearer credential. SMTP, provider and IMAP sources hold encrypted configuration for their transports.")}</span>
          </div>
        </section>
      )}
      {(creating || creatingLocal) && (
        <InboundSourceDialog key="new" source={null} domains={domains} open onClose={closeCreating} onToken={onToken} />
      )}
      {activeEditing && <InboundSourceDialog key={activeEditing.id} source={activeEditing} domains={domains} open onClose={closeEditing} onToken={onToken} />}
      <DeleteInboundSourceDialog source={deleting} onClose={() => setDeleting(null)} />
      {tokenDialog && (
        <InboundTokenDialog token={tokenDialog.token} title={tokenDialog.title} sourceId={tokenDialog.sourceId} onClose={() => setTokenDialog(null)} />
      )}
    </>
  );
}

type WarmupSchedule = Schemas["DirectWarmupSchedule"];

export interface WarmupForm {
  scope: "ip" | "domain";
  target: string;
  startDate: string;
  initialCap: string;
  dailyIncrement: string;
  maxCap: string;
  enabled: boolean;
}

const todayUTC = () => new Date().toISOString().slice(0, 10);

export const emptyWarmupForm: WarmupForm = {
  scope: "domain", target: "", startDate: todayUTC(), initialCap: "25", dailyIncrement: "25", maxCap: "500", enabled: true,
};

export function warmupFormFrom(s: WarmupSchedule): WarmupForm {
  return {
    scope: s.scope, target: s.target, startDate: s.start_date,
    initialCap: String(s.initial_cap), dailyIncrement: String(s.daily_increment), maxCap: String(s.max_cap), enabled: s.enabled,
  };
}

const warmupInt = (s: string): number | null => {
  if (!/^\d+$/.test(s.trim())) return null;
  const n = Number(s);
  return Number.isSafeInteger(n) ? n : null;
};

export function warmupFormValid(f: WarmupForm): boolean {
  const initial = warmupInt(f.initialCap);
  const inc = warmupInt(f.dailyIncrement);
  const max = warmupInt(f.maxCap);
  return f.target.trim() !== "" && /^\d{4}-\d{2}-\d{2}$/.test(f.startDate) &&
    initial !== null && inc !== null && max !== null && max >= 1 && max >= initial;
}

export function warmupBody(f: WarmupForm): Schemas["CreateDirectWarmupScheduleRequest"] {
  return {
    scope: f.scope, target: f.target.trim(), start_date: f.startDate,
    initial_cap: warmupInt(f.initialCap) ?? 0, daily_increment: warmupInt(f.dailyIncrement) ?? 0,
    max_cap: warmupInt(f.maxCap) ?? 1, enabled: f.enabled,
  };
}

function WarmupDialog({ schedule, open, onClose }: { schedule: WarmupSchedule | null; open: boolean; onClose: () => void }) {
  useLocale();
  const create = useCreateDirectWarmupSchedule();
  const update = useUpdateDirectWarmupSchedule();
  const editing = schedule !== null;
  const [form, setForm] = useState<WarmupForm>(() => (schedule ? warmupFormFrom(schedule) : emptyWarmupForm));
  const [error, setError] = useState<string | null>(null);
  const set = (patch: Partial<WarmupForm>) => setForm((f) => ({ ...f, ...patch }));
  const pending = create.isPending || update.isPending;
  const canSubmit = !pending && warmupFormValid(form);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!canSubmit) return;
    setError(null);
    try {
      const body = warmupBody(form);
      if (schedule) {
        const saved = await update.mutateAsync({ id: schedule.id, body });
        toast.success(t("Warm-up schedule updated"), { description: `${saved.scope === "ip" ? t("IP") : t("Domain")} ${saved.target}` });
      } else {
        const saved = await create.mutateAsync(body);
        toast.success(t("Warm-up schedule created"), { description: `${saved.scope === "ip" ? t("IP") : t("Domain")} ${saved.target}` });
      }
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="warmup-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit warm-up schedule") : t("Add warm-up schedule")}</DialogTitle>
          <DialogDescription>{t("The daily cap starts at initial_cap on start_date and grows by daily_increment per UTC day up to max_cap.")}</DialogDescription>
        </DialogHeader>
        <form id="warmup-form" className="grid gap-4" onSubmit={(e) => void submit(e)}>
          <div className="field">
            <span className="field-label">{t("Scope")}</span>
            <Seg label={t("Scope")} value={form.scope} onChange={(scope) => set({ scope })} options={[{ value: "domain", label: t("Domain") }, { value: "ip", label: t("IP") }]} />
          </div>
          <Field id="warmup-target" label={t("Target")} help={form.scope === "ip" ? t("Source IP from HERALD_DIRECT_LOCAL_ADDRS.") : t("Recipient domain, e.g. example.com.")}>
            <Input id="warmup-target" required value={form.target} onChange={(e) => set({ target: e.target.value })} placeholder={form.scope === "ip" ? "203.0.113.5" : "example.com"} data-testid="warmup-target" />
          </Field>
          <Field id="warmup-start-date" label={t("Start date (UTC)")}>
            <Input id="warmup-start-date" type="date" required value={form.startDate} onChange={(e) => set({ startDate: e.target.value })} data-testid="warmup-start-date" />
          </Field>
          <div className="grid grid-cols-3 gap-3">
            <Field id="warmup-initial-cap" label={t("Initial cap")}>
              <Input id="warmup-initial-cap" type="number" min={0} step={1} required value={form.initialCap} onChange={(e) => set({ initialCap: e.target.value })} data-testid="warmup-initial-cap" />
            </Field>
            <Field id="warmup-daily-increment" label={t("Daily increment")}>
              <Input id="warmup-daily-increment" type="number" min={0} step={1} required value={form.dailyIncrement} onChange={(e) => set({ dailyIncrement: e.target.value })} data-testid="warmup-daily-increment" />
            </Field>
            <Field id="warmup-max-cap" label={t("Max cap")}>
              <Input id="warmup-max-cap" type="number" min={1} step={1} required value={form.maxCap} onChange={(e) => set({ maxCap: e.target.value })} data-testid="warmup-max-cap" />
            </Field>
          </div>
          <label className="flex items-center gap-2 text-md">
            <input type="checkbox" checked={form.enabled} onChange={(e) => set({ enabled: e.target.checked })} data-testid="warmup-enabled" />
            {t("Enabled")}
          </label>
          {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        </form>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button type="submit" form="warmup-form" disabled={!canSubmit} data-testid={editing ? "save-warmup-submit" : "create-warmup-submit"}>
            {pending ? t("Saving") : editing ? t("Save changes") : t("Create schedule")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DeleteWarmupDialog({ schedule, onClose }: { schedule: WarmupSchedule | null; onClose: () => void }) {
  useLocale();
  const del = useDeleteDirectWarmupSchedule();
  const [error, setError] = useState<string | null>(null);
  const submit = async () => {
    if (!schedule) return;
    setError(null);
    try {
      await del.mutateAsync(schedule.id);
      toast.success(t("Warm-up schedule deleted"), { description: schedule.target });
      onClose();
    } catch (err) {
      setError(errText(err));
    }
  };
  return (
    <Dialog open={schedule !== null} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="gap-5 rounded-[20px] p-6 sm:max-w-md" data-testid="delete-warmup-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{t("Delete {target}?", { target: schedule?.target ?? "" })}</DialogTitle>
          <DialogDescription>{t("Deleting this warm-up schedule removes its daily counters and uncaps direct delivery for this target.")}</DialogDescription>
        </DialogHeader>
        {error && <p className="text-sm text-gules-text" role="alert">{error}</p>}
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
          <Button variant="secondary" onClick={onClose}>{t("Cancel")}</Button>
          <Button variant="danger" onClick={() => void submit()} disabled={del.isPending} data-testid="confirm-delete-warmup">
            {del.isPending ? t("Deleting") : t("Delete schedule")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function DirectWarmupSection() {
  useLocale();
  const schedules = useDirectWarmupSchedules();
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<WarmupSchedule | null>(null);
  const [deleting, setDeleting] = useState<WarmupSchedule | null>(null);
  if (schedules.isError) return <ErrorState error={schedules.error} retry={() => void schedules.refetch()} />;
  if (!schedules.data) return <Loading rows={2} />;
  const list = schedules.data.data;
  return (
    <section className="section" aria-labelledby="warmup-heading" data-testid="warmup-section">
      <div className="section-head">
        <h2 id="warmup-heading">{t("Direct delivery warm-up")}</h2>
        <span className="meta">{t("{count} schedules", { count: formatNumber(list.length) })}</span>
        <Button variant="secondary" size="sm" onClick={() => setCreating(true)} data-testid="open-create-warmup"><Plus />{t("Add warm-up schedule")}</Button>
      </div>
      <p className="sub">{t("Daily send caps ramping per UTC day for direct delivery: one schedule per source IP or recipient domain. Messages over the cap wait queued for the next UTC day.")}</p>
      {list.length === 0 ? (
        <Empty title={t("No warm-up schedules yet")}>
          {t("Direct delivery is uncapped unless a schedule limits a source IP or recipient domain.")}
        </Empty>
      ) : (
        <table className="table table-stack" aria-label={t("Direct delivery warm-up")} data-testid="warmup-table">
          <thead>
            <tr>
              <th scope="col">{t("Target")}</th>
              <th scope="col">{t("Ramp")}</th>
              <th scope="col">{t("Today")}</th>
              <th scope="col">{t("Status")}</th>
              <th scope="col" className="num"><span className="sr-only">{t("Actions")}</span></th>
            </tr>
          </thead>
          <tbody>
            {list.map((w) => (
              <tr key={w.id} data-testid="warmup-row">
                <td>
                  <div className="two">
                    <span><span className="tag">{w.scope === "ip" ? t("IP") : t("Domain")}</span> <span className="mono">{w.target}</span></span>
                    <span className="s subtle">{t("Starts {date}", { date: w.start_date })}</span>
                  </div>
                </td>
                <td className="mono subtle">{w.initial_cap} -&gt; {w.max_cap} (+{w.daily_increment}/{t("day")})</td>
                <td><span className="tag">{t("{used} of {cap} today", { used: formatNumber(w.today_used), cap: formatNumber(w.today_cap) })}</span></td>
                <td>{w.enabled ? <span className="tag">{t("Enabled")}</span> : <span className="subtle">{t("Paused")}</span>}</td>
                <td className="num">
                  <span className="flex justify-end gap-2">
                    <Button variant="secondary" size="sm" onClick={() => setEditing(w)} data-testid={`edit-warmup-${w.id}`}><Pencil />{t("Edit")}</Button>
                    <Button variant="danger" size="sm" onClick={() => setDeleting(w)} data-testid={`delete-warmup-${w.id}`}><Trash2 />{t("Delete")}</Button>
                  </span>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {creating && <WarmupDialog key="new" schedule={null} open onClose={() => setCreating(false)} />}
      {editing && <WarmupDialog key={editing.id} schedule={editing} open onClose={() => setEditing(null)} />}
      <DeleteWarmupDialog schedule={deleting} onClose={() => setDeleting(null)} />
    </section>
  );
}

type ProviderHealth = Schemas["ProviderHealth"];

/** Cooldown remainder as "45s left" or "4m left". */
export function cooldownLabel(seconds: number): string {
  return seconds < 60 ? t("{seconds}s left", { seconds: formatNumber(seconds) }) : t("{minutes}m left", { minutes: formatNumber(Math.ceil(seconds / 60)) });
}

function healthPill(h: ProviderHealth) {
  if (h.status === "cooldown") {
    const s = statusOf("delayed");
    return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="delayed" label="" />{t("Cooldown · {left}", { left: cooldownLabel(h.cooldown_remaining_seconds) })}</span>;
  }
  if (h.status === "degraded") {
    const s = statusOf("degraded");
    return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="degraded" label="" />{t("Degraded · {count} in a row", { count: formatNumber(h.consecutive_failures) })}</span>;
  }
  const s = statusOf("healthy");
  return <span className={`pill t-${s.tincture}`} data-testid={`health-${h.provider_id}`}><Mark status="healthy" label="" />{t("Healthy")}</span>;
}

function ProviderHealthSection() {
  useLocale();
  const health = useProviderHealth();
  if (health.isError) return <ErrorState error={health.error} retry={() => void health.refetch()} />;
  if (!health.data) return <Loading rows={2} />;
  const list = health.data.data;
  if (list.length === 0) return null;
  return (
    <section className="section" aria-labelledby="provider-health-heading">
      <div className="section-head">
        <h2 id="provider-health-heading">{t("Provider health")}</h2>
        <span className="meta">{t("last 24 h")}</span>
      </div>
      <table className="table table-stack" aria-label={t("Provider health")} data-testid="provider-health-table">
        <colgroup>
          <col />
          <col style={{ width: 230 }} />
          <col style={{ width: 220 }} />
          <col style={{ width: 170 }} />
          <col style={{ width: 170 }} />
        </colgroup>
        <thead>
          <tr>
            <th scope="col">{t("Provider")}</th>
            <th scope="col">{t("Status")}</th>
            <th scope="col" data-sm="hide">{t("24 h sends · ok · failed")}</th>
            <th scope="col" data-sm="hide">{t("Last success")}</th>
            <th scope="col" data-sm="hide">{t("Last failure")}</th>
          </tr>
        </thead>
        <tbody>
          {list.map((h) => (
            <tr key={h.provider_id} data-testid="provider-health-row">
              <td>
                <div className="two">
                  <span>{h.name}</span>
                  <span className="s mono" title={h.provider_id}>{h.provider_id}</span>
                </div>
              </td>
              <td>{healthPill(h)}</td>
              <td className="mono subtle" data-sm="hide">{formatNumber(h.sends_24h)} · {formatNumber(h.successes_24h)} · {formatNumber(h.failures_24h)}</td>
              <td className="subtle" data-sm="hide" title={h.last_success_at ?? undefined}>{h.last_success_at ? formatRelative(h.last_success_at) : t("Never")}</td>
              <td className="subtle" data-sm="hide" title={h.last_failure_at ?? undefined}>{h.last_failure_at ? formatRelative(h.last_failure_at) : t("Never")}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <div className="list-foot">
        <span>{t("A provider that fails transiently three times in a row cools down for five minutes; failover chains skip it meanwhile.")}</span>
      </div>
    </section>
  );
}

export default function Providers() {
  useLocale();
  const project = useProject();
  const navigate = useNavigate();
  const { id } = useParams();
  const providers = useProviders();
  const domains = useDomains();
  const [searchParams, setSearchParams] = useSearchParams();
  const tab = searchParams.get("tab") === "inbound" ? "inbound" : "outbound";
  const [creatingInbound, setCreatingInbound] = useState(false);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Provider | null>(null);
  const [deleting, setDeleting] = useState<Provider | null>(null);
  const [dismissedId, setDismissedId] = useState<string | null>(null);
  const testConnection = useTestProviderConnection();
  const [testingId, setTestingId] = useState<string | null>(null);

  const runTest = (p: Provider) => {
    setTestingId(p.id);
    testConnection.mutate(p.id, {
      onSuccess: (r) => {
        if (r.ok) toast.success(t("Connection succeeded"), { description: t("{name} - {latency} ms", { name: p.name, latency: formatNumber(r.latency_ms) }) });
        else toast.error(t("Connection failed"), { description: r.detail ?? t("{name} could not be reached.", { name: p.name }) });
      },
      onError: (err) => toast.error(t("Connection test failed"), { description: errText(err) }),
      onSettled: () => setTestingId(null),
    });
  };

  const list = providers.data?.data ?? [];
  const domainList = domains.data?.data ?? [];
  const usedBy = (pid: string) => domainList.filter((d) => d.provider_id === pid).map((d) => d.name);

  // A pv_ id from the palette lands here with its edit dialog open.
  const deepLinked = id && dismissedId !== id ? list.find((p) => p.id === id) : undefined;
  const activeEditing = editing ?? deepLinked ?? null;
  const closeEditing = () => {
    setEditing(null);
    if (id) {
      setDismissedId(id);
      void navigate(`/p/${project}/providers`, { replace: true });
    }
  };

  if (tab === "outbound" && providers.isError) return <ErrorState error={providers.error} retry={() => void providers.refetch()} />;
  if (tab === "outbound" && !providers.data) return <Loading rows={4} />;

  return (
    <>
      <PageHead
        title={t("Providers")}
        sub={tab === "inbound"
          ? t("Ways mail enters this project. Credentials are encrypted at rest and write-only; a push source's token is shown once.")
          : t("Outbound transports a domain can select. Credentials are encrypted at rest and write-only - herald never shows them again.")}
        actions={tab === "inbound" ? (
          <>
            <CurlButton path="/v1/inbound-sources" />
            <Button onClick={() => setCreatingInbound(true)} data-testid="open-create-inbound-source"><Plus />{t("Add inbound source")}</Button>
          </>
        ) : (
          <>
            <CurlButton path="/v1/providers" />
            <Button onClick={() => setCreating(true)} data-testid="open-create-provider"><Plus />{t("Add provider")}</Button>
          </>
        )}
      />
      <Tabs
        label={t("Provider direction")}
        idPrefix="provider-direction"
        value={tab}
        onChange={(next) => setSearchParams(next === "inbound" ? { tab: "inbound" } : {})}
        tabs={[
          { value: "outbound", label: t("Outbound") },
          { value: "inbound", label: t("Inbound") },
        ]}
      />
      <div role="tabpanel" id={`provider-direction-panel-${tab}`} aria-labelledby={`provider-direction-${tab}`}>
      {tab === "inbound" ? (
        <InboundSourcesTab domains={domainList} creating={creatingInbound} onCloseCreating={() => setCreatingInbound(false)} />
      ) : list.length === 0 ? (
        <Empty title={t("No providers yet")} action={<Button onClick={() => setCreating(true)}><Plus />{t("Add provider")}</Button>}>
          {t("Domains without a selection still send through the instance provider from the environment. Add a provider row to give a domain its own SES, SMTP, Postmark or SendGrid credentials.")}
        </Empty>
      ) : (
        <section className="section" aria-labelledby="providers-heading">
          <div className="section-head">
            <h2 id="providers-heading">{t("Providers")}</h2>
            <span className="meta">{tn(list.length, "{count} configured")}</span>
          </div>
          <table className="table table-stack" aria-label={t("Providers")} data-testid="providers-table">
            <colgroup>
              <col />
              <col style={{ width: 90 }} />
              <col style={{ width: 210 }} />
              <col style={{ width: 110 }} />
              <col style={{ width: 170 }} />
              <col style={{ width: 90 }} />
              <col style={{ width: 260 }} />
            </colgroup>
            <thead>
              <tr>
                <th scope="col">{t("Provider")}</th>
                <th scope="col">{t("Type")}</th>
                <th scope="col" data-sm="hide">{t("Routing")}</th>
                <th scope="col" data-sm="hide">{t("Credentials")}</th>
                <th scope="col" data-sm="hide">{t("Used by")}</th>
                <th scope="col" data-sm="hide">{t("Updated")}</th>
                <th scope="col" className="num" data-sm="end"><span className="sr-only">{t("Actions")}</span></th>
              </tr>
            </thead>
            <tbody>
              {list.map((p) => {
                const users = usedBy(p.id);
                return (
                  <tr key={p.id} data-testid="provider-row">
                    <td>
                      <div className="two">
                        <span>{p.name}</span>
                        <span className="s mono" title={p.id}>{p.id}</span>
                      </div>
                    </td>
                    <td><span className="tag">{p.type.toUpperCase()}</span></td>
                    <td className="mono subtle" data-sm="hide">{routingSummary(p)}</td>
                    <td data-sm="hide">{p.credentials_set ? <span className="tag">{t("Set")}</span> : <span className="subtle">{t("Not set")}</span>}</td>
                    <td data-sm="hide">{users.length > 0 ? users.join(", ") : <span className="subtle">{t("Not selected")}</span>}</td>
                    <td className="subtle" data-sm="hide" title={p.updated_at}>{formatRelative(p.updated_at)}</td>
                    <td className="num provider-actions" data-sm="end">
                      <span className="flex justify-end gap-2">
                        <Button variant="secondary" size="sm" onClick={() => runTest(p)} disabled={testingId === p.id} data-testid={`test-connection-${p.id}`}><PlugZap />{t("Test")}</Button>
                        <Button variant="secondary" size="sm" onClick={() => setEditing(p)} data-testid={`edit-${p.id}`}><Pencil />{t("Edit")}</Button>
                        <Button variant="danger" size="sm" onClick={() => setDeleting(p)} data-testid={`delete-${p.id}`}><Trash2 />{t("Delete")}</Button>
                      </span>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div className="list-foot">
            <span>{t("A domain selects its provider on the ")}<Link className="link" to={`/p/${project}/domains`}>{t("Domains")}</Link>{t(" screen. Without a selection it uses the instance provider.")}</span>
          </div>
        </section>
      )}
      {tab === "outbound" && list.length > 0 && <ProviderHealthSection />}
      {tab === "outbound" && <DirectWarmupSection />}
      </div>
      {creating && <ProviderDialog key="new" provider={null} open={creating} onClose={() => setCreating(false)} />}
      {activeEditing && <ProviderDialog key={activeEditing.id} provider={activeEditing} open onClose={closeEditing} />}
      <DeleteProviderDialog provider={deleting} usedBy={deleting ? usedBy(deleting.id) : []} onClose={() => setDeleting(null)} />
    </>
  );
}
