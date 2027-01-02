import { Select } from "@/components/ui/select";
import { Inbox, Mail, PlugZap, Plus, RotateCw, Server, Trash2, Pencil, Webhook } from "lucide-react";
import { useState, type FormEvent } from "react";
import { useNavigate, useParams } from "react-router";
import { toast } from "sonner";

import type { Schemas } from "@/api/client";
import { useCreateInboundSource, useDeleteInboundSource, useInboundSources, useRotateInboundSourceToken, useTestInboundSource, useUpdateInboundSource } from "@/api/queries/providers";
import { usePosture } from "@/api/queries/stats";
import { CopyButton } from "@/components/brand/copy-button";
import { DispatchMap, type MapLink, type MapNode } from "@/components/brand/dispatch-map";
import { Status } from "@/components/brand/marks";
import { Empty, ErrorState, Loading, Seg } from "@/components/common";
import { UnitCard } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tn, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";

import { errText, Field, portOf, selectClass } from "./providers-shared";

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
  accessKeyId: string;
  secretAccessKey: string;
  region: string;
  topicArn: string;
  bucketName: string;
  signingKey: string;
  webhookUsername: string;
  webhookPassword: string;
  publicKey: string;
}

export const emptyInboundSourceForm: InboundSourceForm = {
  name: "", type: "push", domainId: "", enabled: true,
  host: "", port: "", username: "", password: "", folder: "", moveToFolder: "", deleteAfter: false, apiKey: "", signingSecret: "", accessToken: "", mailboxId: "", accountId: "", mapperJSON: "",
  accessKeyId: "", secretAccessKey: "", region: "eu-central-1", topicArn: "", bucketName: "", signingKey: "", webhookUsername: "", webhookPassword: "", publicKey: "",
};

const TOKEN_BEARING = new Set<InboundSourceType>(["push", "ses", "mailgun", "postmark", "sendgrid", "webhook"]);

export function inboundEndpointURL(type: InboundSourceType, sourceId: string, token: string): string {
  const origin = typeof window !== "undefined" ? window.location.origin : "";
  switch (type) {
    case "ses": return `${origin}/v1/inbound/ses/${token}`;
    case "mailgun": return `${origin}/v1/inbound/mailgun/${token}`;
    case "postmark": return `${origin}/v1/inbound/postmark/${token}`;
    case "sendgrid": return `${origin}/v1/inbound/sendgrid/${token}`;
    case "webhook": return `${origin}/v1/inbound/webhook/${token}`;
    default: return `${origin}/v1/inbound-sources/${sourceId}/push`;
  }
}

/** One-line routing summary: token prefix for token-bearing sources, or host:port for pulled transports. */
export function inboundSummary(src: InboundSource): string {
  if (TOKEN_BEARING.has(src.type)) return src.token_prefix ? t("{type} token {prefix}...", { type: src.type === "push" ? "Push" : src.type.toUpperCase(), prefix: src.token_prefix }) : t("Token");
  if (!src.host) return t("No host set");
  return src.port ? `${src.host}:${src.port}` : src.host;
}

function inboundCreds(f: InboundSourceForm): Schemas["InboundSourceCredentials"] | undefined {
  const creds: Schemas["InboundSourceCredentials"] = {};
  if (f.type === "ses") {
    if (f.accessKeyId !== "") creds.access_key_id = f.accessKeyId;
    if (f.secretAccessKey !== "") creds.secret_access_key = f.secretAccessKey;
    if (f.region.trim() !== "") creds.region = f.region.trim();
    if (f.topicArn.trim() !== "") creds.topic_arn = f.topicArn.trim();
    if (f.bucketName.trim() !== "") creds.bucket_name = f.bucketName.trim();
  } else if (f.type === "mailgun") {
    if (f.signingKey !== "") creds.signing_key = f.signingKey;
  } else if (f.type === "postmark") {
    if (f.webhookUsername !== "") creds.webhook_username = f.webhookUsername;
    if (f.webhookPassword !== "") creds.webhook_password = f.webhookPassword;
  } else if (f.type === "sendgrid") {
    if (f.publicKey.trim() !== "") creds.public_key = f.publicKey.trim();
  } else if (f.type === "provider") {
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
  const isToken = TOKEN_BEARING.has(f.type);
  const creds = f.type === "push" ? undefined : inboundCreds(f);
  return {
    name: f.name.trim(),
    type: f.type,
    enabled: f.enabled,
    ...(f.domainId !== "" ? { domain_id: f.domainId } : {}),
    ...(!isToken && f.host.trim() !== "" ? { host: f.host.trim() } : {}),
    ...(!isToken && port !== undefined ? { port } : {}),
    ...(!isToken && f.username.trim() !== "" ? { username: f.username.trim() } : {}),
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
    region: "", // Credentials are write-only. A rename must preserve the stored region.
    name: src.name,
    type: src.type,
    domainId: src.domain_id ?? "",
    enabled: src.enabled,
    host: src.host ?? "",
    port: src.port ? String(src.port) : "",
    username: src.username ?? "",
  };
}


function InboundTokenDialog({ token, title, sourceId, type, onClose }: { token: string; title: string; sourceId: string; type: InboundSourceType; onClose: () => void }) {
  useLocale();
  const endpointURL = inboundEndpointURL(type, sourceId, token);
  return (
    <Dialog open onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="max-h-[85vh] overflow-y-auto gap-5 rounded-[20px] p-6 sm:max-w-lg" data-testid="inbound-token-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{title}</DialogTitle>
          <DialogDescription>
            {t("Shown once. Store it now - herald keeps only its hash. Rotating revokes the previous token immediately.")}
          </DialogDescription>
        </DialogHeader>
        <div className="grid gap-3">
          <div className="field">
            <span className="field-label">{t("Token")}</span>
            <div className="flex items-center gap-2">
              <code className="block min-w-0 flex-1 rounded-md border border-border bg-bg-subtle px-3 py-2 font-mono text-sm break-all select-all" data-testid="inbound-token-value">{token}</code>
              <CopyButton value={token} label={t("Copy token")} />
            </div>
          </div>
          <div className="field">
            <span className="field-label">{t("Endpoint URL")}</span>
            <div className="flex items-center gap-2">
              <code className="block min-w-0 flex-1 rounded-md border border-border bg-bg-subtle px-3 py-2 font-mono text-xs break-all select-all" data-testid="inbound-endpoint-url">{endpointURL}</code>
              <CopyButton value={endpointURL} label={t("Copy endpoint URL")} />
            </div>
          </div>
          {type === "ses" ? (
            <p className="text-sm text-fg-muted">
              {t("In AWS SES, create a Receipt Rule with an S3 action writing to your bucket and an SNS action notifying your topic. Subscribe this exact HTTPS URL to the topic; herald verifies the SNS signature and auto-confirms. Pin the topic ARN and bucket in the source, then use Test to check S3 access.")}
            </p>
          ) : type === "push" ? (
            <p className="text-sm text-fg-muted">
              {t("Push raw mail to this URL with ")}<code className="font-mono">Authorization: Bearer ins_...</code>.
            </p>
          ) : (
            <p className="text-sm text-fg-muted">
              {t("Configure the upstream provider to POST inbound mail events directly to this URL.")}
            </p>
          )}
        </div>
        <DialogFooter className="mx-0 mb-0 rounded-none border-0 bg-transparent p-0">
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
  const project = useProject();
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

  const canSubmit = !pending && form.name.trim() !== ""
    && ((type !== "imap" && type !== "jmap") || form.host.trim() !== "")
    && (form.port.trim() === "" || portOf(form.port) !== undefined)
    && (editing || type !== "ses" || (form.accessKeyId.trim() !== "" && form.secretAccessKey.trim() !== ""))
    && (editing || type !== "mailgun" || form.signingKey.trim() !== "");
  const credHelp = editing ? t("Leave blank to keep the stored credentials. Filling any field replaces the stored set.") : undefined;

  return (
    <Dialog open={open} onOpenChange={(o) => { if (!o) onClose(); }}>
      <DialogContent className="flex max-h-[85vh] flex-col gap-5 overflow-hidden rounded-[20px] p-6 sm:max-w-lg" data-testid="inbound-source-dialog">
        <DialogHeader>
          <DialogTitle className="text-lg font-semibold">{editing ? t("Edit {name}", { name: source?.name ?? "" }) : t("Add an inbound source")}</DialogTitle>
          <DialogDescription>
            {t("Credentials are encrypted with the instance key and write-only: herald never returns them after this.")}
          </DialogDescription>
        </DialogHeader>
        <form id="inbound-source-form" className="grid min-h-0 flex-1 gap-4 overflow-y-auto pe-1" onSubmit={(e) => void submit(e)}>
          <Field id="inbound-source-name" label={t("Name")}>
            <Input id="inbound-source-name" required maxLength={120} value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder="Cloudflare Worker push" data-testid="inbound-source-name" />
          </Field>
          {editing ? (
            <p className="text-sm text-fg-muted">{t("Type ")}<b>{source.type.toUpperCase()}</b>{t(" - a source's type cannot be changed; create a new source instead.")}</p>
          ) : (
            <div className="field">
              <span className="field-label">{t("Type")}</span>
              <Seg
                wrap
                label={t("Inbound source type")}
                value={form.type}
                onChange={(next) => set({ type: next })}
                options={[
                  { value: "push", label: "Push" },
                  { value: "ses", label: "SES (S3+SNS)" },
                  { value: "mailgun", label: "Mailgun" },
                  { value: "postmark", label: "Postmark" },
                  { value: "sendgrid", label: "SendGrid" },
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
          <div className="grid gap-4 sm:grid-cols-2">
            <Field id="inbound-source-domain" label={t("Domain (optional)")}>
              <Select id="inbound-source-domain" className={selectClass} value={form.domainId} onChange={(e) => set({ domainId: e.target.value })} data-testid="inbound-source-domain">
                <option value="">{t("Whole project")}</option>
                {domains.map((d) => (
                  <option key={d.id} value={d.id}>{d.name}</option>
                ))}
              </Select>
            </Field>
            <Field id="inbound-source-enabled" label={t("State")}>
              <Select id="inbound-source-enabled" className={selectClass} value={form.enabled ? "enabled" : "disabled"} onChange={(e) => set({ enabled: e.target.value === "enabled" })} data-testid="inbound-source-enabled">
                <option value="enabled">{t("Enabled")}</option>
                <option value="disabled">{t("Disabled")}</option>
              </Select>
            </Field>
          </div>
          {type === "push" ? (
            <p className="text-sm text-fg-muted">
              {t("Push sources post raw mail to herald's HTTP endpoint. Herald generates a token for this source and shows it once, when the source is created.")}
            </p>
          ) : type === "ses" ? (
            <>
              <p className="text-sm text-fg-muted">
                {t("Receives AWS SES receipt-rule notifications via SNS and fetches raw MIME objects from S3 before returning 200. Pin TopicArn and S3 bucket for least privilege.")}
              </p>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field id="inbound-source-aws-key" label={t("AWS access key ID")} help={credHelp}>
                  <Input id="inbound-source-aws-key" required={!editing} autoComplete="off" value={form.accessKeyId} onChange={(e) => set({ accessKeyId: e.target.value })} data-testid="inbound-source-aws-key" />
                </Field>
                <Field id="inbound-source-aws-secret" label={t("AWS secret access key")} help={credHelp}>
                  <Input id="inbound-source-aws-secret" required={!editing} type="password" autoComplete="new-password" value={form.secretAccessKey} onChange={(e) => set({ secretAccessKey: e.target.value })} data-testid="inbound-source-aws-secret" />
                </Field>
              </div>
              <div className="grid gap-4 sm:grid-cols-2">
                <Field id="inbound-source-region" label={t("AWS region")} help={editing ? credHelp : undefined}>
                  <Input id="inbound-source-region" value={form.region} onChange={(e) => set({ region: e.target.value })} placeholder="eu-central-1" data-testid="inbound-source-region" />
                </Field>
                <Field id="inbound-source-bucket" label={t("S3 bucket allowlist (optional)")}>
                  <Input id="inbound-source-bucket" maxLength={63} value={form.bucketName} onChange={(e) => set({ bucketName: e.target.value })} placeholder="my-ses-inbound-bucket" data-testid="inbound-source-bucket" />
                </Field>
              </div>
              <Field id="inbound-source-topic-arn" label={t("SNS topic ARN pin (optional)")} help={t("When set, notifications from any other SNS topic are rejected with 403.")}>
                <Input id="inbound-source-topic-arn" maxLength={512} value={form.topicArn} onChange={(e) => set({ topicArn: e.target.value })} placeholder="arn:aws:sns:eu-central-1:123456789012:ses-inbound" data-testid="inbound-source-topic-arn" />
              </Field>
            </>
          ) : type === "mailgun" ? (
            <Field id="inbound-source-signing-key" label={t("Mailgun signing key")} help={credHelp ?? t("Verifies HMAC-SHA256 signatures on Mailgun Routes posts.")}>
              <Input id="inbound-source-signing-key" type="password" autoComplete="new-password" value={form.signingKey} onChange={(e) => set({ signingKey: e.target.value })} data-testid="inbound-source-signing-key" />
            </Field>
          ) : type === "postmark" ? (
            <div className="grid gap-4 sm:grid-cols-2">
              <Field id="inbound-source-wh-user" label={t("Basic Auth user (optional)")} help={credHelp}>
                <Input id="inbound-source-wh-user" autoComplete="off" value={form.webhookUsername} onChange={(e) => set({ webhookUsername: e.target.value })} data-testid="inbound-source-wh-user" />
              </Field>
              <Field id="inbound-source-wh-pass" label={t("Basic Auth password (optional)")} help={t("Send together with user, or leave both empty.")}>
                <Input id="inbound-source-wh-pass" type="password" autoComplete="new-password" value={form.webhookPassword} onChange={(e) => set({ webhookPassword: e.target.value })} data-testid="inbound-source-wh-pass" />
              </Field>
            </div>
          ) : type === "sendgrid" ? (
            <div className="field">
              <Label htmlFor="inbound-source-public-key">{t("ECDSA P-256 public key (optional)")}</Label>
              <Textarea id="inbound-source-public-key" rows={3} className="font-mono text-xs" value={form.publicKey} onChange={(e) => set({ publicKey: e.target.value })} placeholder="MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE..." data-testid="inbound-source-public-key" />
              <p className="field-help">{credHelp ?? t("When set, herald verifies SendGrid Inbound Parse signatures.")}</p>
            </div>
          ) : (
            <>
              <Field id="inbound-source-host" label={type === "imap" || type === "jmap" ? t("Host") : t("Host (optional)")} help={type === "imap" ? t("An IMAP source polls this mailbox host.") : type === "jmap" ? t("A JMAP source needs its server base URL over HTTPS.") : undefined}>
                <Input id="inbound-source-host" required={type === "imap" || type === "jmap"} maxLength={253} value={form.host} onChange={(e) => set({ host: e.target.value })} placeholder={type === "jmap" ? "https://mail.example.com" : type === "graph" ? "https://graph.microsoft.com" : type === "gmail" ? "https://gmail.googleapis.com" : "imap.example.net"} data-testid="inbound-source-host" />
              </Field>
              <div className="grid gap-4 sm:grid-cols-2">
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
                  <div className="grid gap-4 sm:grid-cols-2">
                    <Field id="inbound-source-folder" label={t("Folder (optional)")} help={t("Blank polls the INBOX.")}>
                      <Input id="inbound-source-folder" maxLength={512} value={form.folder} onChange={(e) => set({ folder: e.target.value })} placeholder="INBOX" data-testid="inbound-source-folder" />
                    </Field>
                    <Field id="inbound-source-move-to" label={t("Move stored mail to (optional)")}>
                      <Input id="inbound-source-move-to" maxLength={512} value={form.moveToFolder} onChange={(e) => set({ moveToFolder: e.target.value })} placeholder="Archive" data-testid="inbound-source-move-to" />
                    </Field>
                  </div>
                  <label className="flex items-center gap-2 text-sm">
                    <Checkbox id="inbound-source-delete-after" checked={form.deleteAfter} onCheckedChange={(v) => set({ deleteAfter: v })} data-testid="inbound-source-delete-after" />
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
                  {(type === "gmail" || type === "graph") && source && (
                    <a
                      href={`/v1/inbound-sources/oauth/start?provider=${type}&source_id=${encodeURIComponent(source.id)}&project=${encodeURIComponent(project)}`}
                      className="link inline-flex w-fit items-center gap-1 text-xs font-medium"
                      data-testid="inbound-source-oauth-connect"
                    >
                      {type === "gmail" ? t("Connect with Google OAuth") : t("Connect with Microsoft OAuth")}
                    </a>
                  )}
                  {type === "jmap" && (
                    <Field id="inbound-source-password" label={t("Password (Basic auth alternative)")} help={credHelp}>
                      <Input id="inbound-source-password" type="password" autoComplete="new-password" value={form.password} onChange={(e) => set({ password: e.target.value })} data-testid="inbound-source-password" />
                    </Field>
                  )}
                  {type === "jmap" && (
                  <div className="grid gap-4 sm:grid-cols-2">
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
        <DialogFooter className="mx-0 mb-0 shrink-0 rounded-none border-t border-border bg-transparent p-0 pt-4">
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

export function InboundSourcesTab({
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
  const posture = usePosture();
  const mx = posture.data?.mx;
  const rotate = useRotateInboundSourceToken();
  const testSource = useTestInboundSource();
  const [testingId, setTestingId] = useState<string | null>(null);
  const [creatingLocal, setCreatingLocal] = useState(false);
  const [editing, setEditing] = useState<InboundSource | null>(null);
  const [deleting, setDeleting] = useState<InboundSource | null>(null);
  const [tokenDialog, setTokenDialog] = useState<{ token: string; title: string; sourceId: string; type: InboundSourceType } | null>(null);
  const [dismissedId, setDismissedId] = useState<string | null>(null);

  const list = sources.data?.data ?? [];
  const domainName = (src: InboundSource) => domains.find((d) => d.id === src.domain_id)?.name;
  const sourceIcon = (type: InboundSourceType) => {
    if (TOKEN_BEARING.has(type)) return <Webhook />;
    if (type === "smtp") return <Server />;
    if (type === "imap" || type === "jmap") return <Inbox />;
    return <Mail />;
  };
  const wholeProjectNode: MapNode = { id: "whole-project", name: t("Whole project"), note: t("Unscoped inbound mail"), status: "received" };
  const mapTargets: MapNode[] = [];
  const mapLinks: MapLink[] = [];
  for (const src of list) {
    const targetId = src.domain_id && domainName(src) ? src.domain_id : wholeProjectNode.id;
    if (!mapTargets.some((n) => n.id === targetId)) {
      if (targetId === wholeProjectNode.id) mapTargets.push(wholeProjectNode);
      else {
        const d = domains.find((x) => x.id === targetId);
        if (d) mapTargets.push({ id: d.id, name: d.name, note: d.receiving ? t("Receiving") : t("Domain"), status: d.status });
      }
    }
    mapLinks.push({ from: src.id, to: targetId });
  }
  const onToken = (token: string, src: InboundSource) => setTokenDialog({ token, title: t("{name} token", { name: src.name }), sourceId: src.id, type: src.type });

  const onTest = (src: InboundSource) => {
    setTestingId(src.id);
    testSource.mutate(src.id, {
      onSuccess: (res) => {
        if (res.ok) toast.success(t("Connection succeeded"), { description: res.detail ?? t("{name} - {latency} ms", { name: src.name, latency: formatNumber(res.latency_ms) }) });
        else toast.error(t("Connection failed"), { description: res.detail ?? t("{name} could not be reached.", { name: src.name }) });
      },
      onError: (err) => toast.error(t("Connection test failed"), { description: errText(err) }),
      onSettled: () => setTestingId(null),
    });
  };

  const onRotate = async (src: InboundSource) => {
    try {
      const r = await rotate.mutateAsync(src.id);
      setTokenDialog({ token: r.token, title: t("{name} token rotated", { name: src.name }), sourceId: src.id, type: src.type });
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
      {mx?.enabled && (
        <section className="section card" data-testid="inbound-builtin-mx">
          <div className="card-head">
            <h2 className="inline-flex items-center gap-2"><Server size={16} aria-hidden="true" />{t("Built-in MX listener")}</h2>
            <span className="pill"><Status status="ok">{t("Built-in MX enabled")}</Status></span>
          </div>
          <div className="cols cols-3 gap-4">
            <div><div className="gate-k">{t("Hostname")}</div><div className="font-mono text-sm">{mx.domain || t("Configured host")}</div></div>
            <div><div className="gate-k">{t("TLS")}</div><div className="font-medium">{mx.tls_mode}</div></div>
            <div><div className="gate-k">{t("Sender authentication")}</div><div className="font-medium">{mx.verify_auth ? t("On") : t("Off")}</div></div>
          </div>
          <p className="field-help mt-4">{t("Herald accepts SMTP mail for receiving domains pointed at this host. Outbound providers such as SES or SMTP do not create an inbound source automatically; add a source below only for provider-managed or mailbox inbound.")}</p>
        </section>
      )}
      {list.length === 0 ? (
        <Empty title={mx?.enabled ? t("No additional inbound sources") : t("No inbound sources yet")} action={<Button onClick={() => setCreatingLocal(true)}><Plus />{t("Add inbound source")}</Button>}>
          {mx?.enabled
            ? t("Built-in MX delivers mail for receiving domains pointed at {host}. Add a push, provider or mailbox source only for another inbound path.", { host: mx.domain || t("Configured host") })
            : t("A push source gives one pusher its own token and endpoint; SMTP, provider and IMAP sources hold the encrypted configuration their transports use to deliver mail into this project.")}
        </Empty>
      ) : (
        <>
          <DispatchMap
            from={list.map((src) => ({ id: src.id, name: src.name, note: src.type.toUpperCase(), status: src.enabled ? "ok" : "disabled" }))}
            to={mapTargets}
            links={mapLinks}
            busy={null}
            fromLabel={t("Inbound sources")}
            toLabel={t("Destinations")}
            ariaLabel={t("Which inbound source delivers into which domain")}
          />
          <section className="section" aria-labelledby="inbound-sources-heading">
            <div className="section-head">
              <h2 id="inbound-sources-heading">{t("Inbound sources")}</h2>
              <span className="meta">{tn(list.length, "{count} configured")}</span>
            </div>
            <ul className="units" aria-label={t("Inbound sources")} data-testid="inbound-sources-table">
              {list.map((src) => (
                <UnitCard
                  key={src.id}
                  testId="inbound-source-row"
                  icon={sourceIcon(src.type)}
                  name={src.name}
                  kind={src.type.toUpperCase()}
                  figure={inboundSummary(src)}
                  id={src.id}
                  off={!src.enabled}
                  state={<Status status={src.enabled ? "ok" : "disabled"}>{src.enabled ? t("Enabled") : t("Disabled")}</Status>}
                  facts={[
                    { k: t("Domain"), v: domainName(src) ?? t("Whole project") },
                    { k: t("Credentials"), v: src.type === "push" ? t("Token") : src.credentials_set ? t("Set") : t("Not set") },
                    { k: t("Last used"), v: src.last_used_at ? formatRelative(src.last_used_at) : t("Never used") },
                  ]}
                  acts={
                    <>
                      {src.type === "ses" && (
                        <Button variant="secondary" size="sm" onClick={() => onTest(src)} disabled={testingId === src.id} aria-label={t("Test connection for {name}", { name: src.name })} title={t("Check S3 bucket access with the stored credentials")} data-testid={`test-inbound-${src.id}`}><PlugZap />{t("Test")}</Button>
                      )}
                      {TOKEN_BEARING.has(src.type) && (
                        <Button variant="secondary" size="sm" onClick={() => void onRotate(src)} aria-label={t("Rotate token for {name}", { name: src.name })} title={t("Rotate token - the old token stops working at once")} data-testid={`rotate-${src.id}`}><RotateCw />{t("Rotate")}</Button>
                      )}
                      <span className="acts">
                        <Button variant="ghost" size="icon-sm" aria-label={t("Edit")} title={t("Edit")} onClick={() => setEditing(src)} data-testid={`edit-${src.id}`}><Pencil /></Button>
                        <Button variant="ghost" size="icon-sm" className="act-danger" aria-label={t("Delete")} title={t("Delete")} onClick={() => setDeleting(src)} data-testid={`delete-${src.id}`}><Trash2 /></Button>
                      </span>
                    </>
                  }
                />
              ))}
            </ul>
            <div className="list-foot">
              <span>{t("A push source receives raw mail at ")}<code className="font-mono">POST /v1/inbound-sources/{"{id}"}/push</code>{t(" with its token as a bearer credential. SMTP, provider and IMAP sources hold encrypted configuration for their transports.")}</span>
            </div>
          </section>
        </>
      )}
      {(creating || creatingLocal) && (
        <InboundSourceDialog key="new" source={null} domains={domains} open onClose={closeCreating} onToken={onToken} />
      )}
      {activeEditing && <InboundSourceDialog key={activeEditing.id} source={activeEditing} domains={domains} open onClose={closeEditing} onToken={onToken} />}
      <DeleteInboundSourceDialog source={deleting} onClose={() => setDeleting(null)} />
      {tokenDialog && (
        <InboundTokenDialog token={tokenDialog.token} title={tokenDialog.title} sourceId={tokenDialog.sourceId} type={tokenDialog.type} onClose={() => setTokenDialog(null)} />
      )}
    </>
  );
}

