import { Select } from "@/components/ui/select";
import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router";
import { toast } from "sonner";

import { KeyRound, Trash2 } from "lucide-react";

import { ApiError, type Schemas } from "@/api/client";
import { useMe } from "@/api/queries/auth";
import { useCreateInvite, useInvites, useMembers, useRemoveMember, useRevokeInvite, useUpdateMemberRole } from "@/api/queries/members";
import { useProjectRecord, useSetProjectDefaultProvider } from "@/api/queries/projects";
import { useProviders } from "@/api/queries/providers";
import { useAlertThresholds, useUpdateAlertThresholds, useAuditEvents, useProjectRateLimits, useVerifyAuditChain, useRetentionSettings, useSetProjectRateLimits, useTrackingSettings, useUpdateRetentionSettings, useUpdateTrackingSettings, useVerifyTrackingDomain } from "@/api/queries/settings";
import { CurlButton, Empty, ErrorState, Loading, PageHead, Seg, Tabs } from "@/components/common";
import { Plaque } from "@/components/detail";
import { Mark } from "@/components/brand/marks";
import { PosturePanel } from "@/components/posture-panel";
import { actorLabel, eventWords } from "@/components/timeline";
import { Button, buttonVariants } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { NumberField } from "@/components/ui/number-field";
import { formatNumber, formatRelative } from "@/lib/format";
import { t, tText, useLocale } from "@/lib/i18n";
import { useProject } from "@/lib/project";
import { routeForId } from "@/shell/nav";

import { AppearanceTab } from "./settings-appearance";
import { CampaignsTab } from "./settings-campaigns";
import { InstanceSettingsTab } from "./settings-instance";
import { UsageLimitsTab } from "./settings-limits";
import { SecuritySettingsTab } from "./settings-security";
import { AlertGlance, LinkGlance, RateGlance, RetentionGlance } from "./settings-glance";

type Tab = "project" | "appearance" | "instance" | "security" | "sovereignty" | "members" | "retention" | "tracking" | "rate-limits" | "campaigns" | "limits" | "alerts" | "audit";
type Retention = Schemas["RetentionSettings"];
type Member = Schemas["Member"];
type Role = Member["role"];

const ROLES: { value: Role; label: string }[] = [
  { value: "owner", label: "Owner" },
  { value: "admin", label: "Admin" },
  { value: "developer", label: "Developer" },
  { value: "viewer", label: "Viewer" },
];

const roleSelectClass = "h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg";

/** Whether the caller may change this member's role or remove them: admins and owners manage members, owners alone manage owners, and nobody manages themselves. */
export function canManageMember(callerRole: string, selfId: string, member: Member): boolean {
  if (member.id === selfId) return false;
  if (callerRole !== "admin" && callerRole !== "owner") return false;
  return member.role !== "owner" || callerRole === "owner";
}

type RateLimits = Schemas["ProjectRateLimits"];

const days = (s: string): number | null => {
  if (!/^\d+$/.test(s.trim())) return null;
  const n = Number(s);
  return n <= 36_500 ? n : null;
};

/** Only the fields that changed, or null when nothing valid changed. */
export function retentionBody(cur: Retention, inbound: string, outbound: string, expire = cur.expire_attachments ?? false): Schemas["RetentionSettingsUpdate"] | null {
  const inD = days(inbound);
  const outD = days(outbound);
  if (inD === null || outD === null) return null;
  const body: Schemas["RetentionSettingsUpdate"] = {};
  if (inD !== cur.inbound_days) body.inbound_days = inD;
  if (outD !== cur.outbound_days) body.outbound_days = outD;
  if (expire !== (cur.expire_attachments ?? false)) body.expire_attachments = expire;
  return Object.keys(body).length ? body : null;
}

export function retentionInvalid(inbound: string, outbound: string): boolean {
  return days(inbound) === null || days(outbound) === null;
}

/** One override field: empty is null (the instance default), digits are the value, anything else is invalid (undefined). */
const rateValue = (s: string): number | null | undefined => {
  const v = s.trim();
  if (v === "") return null;
  if (!/^\d+$/.test(v)) return undefined;
  const n = Number(v);
  return Number.isSafeInteger(n) ? n : undefined;
};

/** The full-replace PUT body (both fields, explicit nulls), or null when a field is invalid. */
export function rateLimitBody(key: string, project: string): Schemas["ProjectRateLimitsUpdate"] | null {
  const k = rateValue(key);
  const p = rateValue(project);
  if (k === undefined || p === undefined) return null;
  return { key_per_minute: k, project_per_minute: p };
}

export function rateLimitInvalid(key: string, project: string): boolean {
  return rateValue(key) === undefined || rateValue(project) === undefined;
}

export function rateLimitsChanged(cur: RateLimits, body: Schemas["ProjectRateLimitsUpdate"]): boolean {
  return body.key_per_minute !== cur.key_per_minute || body.project_per_minute !== cur.project_per_minute;
}

function ProjectTab() {
  useLocale();
  const project = useProject();
  const me = useMe();
  if (me.isError) return <ErrorState error={me.error} retry={() => void me.refetch()} />;
  if (!me.data) return <Loading rows={3} />;
  const p = me.data.projects.find((x) => x.slug === project);
  if (!p) {
    return (
      <Empty title={t("No project by that name")}>
        <p>{t("This account cannot see a project called {project}.", { project })}</p>
      </Empty>
    );
  }
  return (
    <>
      <Plaque
        label={t("Project")}
        testId="project-info"
        facts={[
          { k: t("Name"), v: p.name },
          { k: t("Slug"), v: p.slug, copy: p.slug },
          { k: t("Project ID"), v: p.id, copy: p.id },
          { k: t("Your role"), v: tText(p.role) },
          { k: t("Domains"), v: p.domains },
        ]}
      />
      <DefaultProvider slug={project} />
      <section className="section" aria-label={t("Workspace management")} data-testid="workspace-links">
        <p className="sub">{t("Create another workspace or group projects under an organization.")}</p>
        <div className="actions mt-3">
          <Link className={buttonVariants({ variant: "secondary", size: "sm" })} to={`/p/${project}/projects`}>{t("Projects")}</Link>
          <Link className={buttonVariants({ variant: "secondary", size: "sm" })} to={`/p/${project}/organizations`}>{t("Organizations")}</Link>
        </div>
      </section>
    </>
  );
}

function DefaultProvider({ slug }: { slug: string }) {
  useLocale();
  const record = useProjectRecord(slug);
  if (record.isError) {
    // GET /v1/projects/{slug} is admin-only; other roles still see the info above.
    if (record.error instanceof ApiError && record.error.status === 403) {
      return (
        <p className="sub" data-testid="default-provider-admin-only">
          {t("Only project admins can see or change the default provider.")}
        </p>
      );
    }
    return <ErrorState error={record.error} retry={() => void record.refetch()} />;
  }
  if (!record.data) return <Loading rows={2} />;
  // Key remounts the form when the saved value changes, so drafts start from it.
  return <DefaultProviderForm key={record.data.default_provider_id ?? ""} slug={slug} cur={record.data.default_provider_id ?? null} />;
}

function DefaultProviderForm({ slug, cur }: { slug: string; cur: string | null }) {
  useLocale();
  const providers = useProviders();
  const save = useSetProjectDefaultProvider(slug);
  const rows = providers.data?.data ?? [];
  const [choice, setChoice] = useState(cur ?? "");
  const body = defaultProviderBody(cur, choice);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || !("default_provider_id" in body) || save.isPending) return;
    save.mutate(body.default_provider_id ?? null, {
      onSuccess: () => toast.success(t("Default provider updated")),
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };

  if (providers.isError) return <ErrorState error={providers.error} retry={() => void providers.refetch()} />;
  if (!providers.data) return <Loading rows={2} />;
  return (
    <form className="grid max-w-4xl gap-5" onSubmit={onSubmit} data-testid="default-provider-form">
      <div className="field">
        <Label htmlFor="default-provider">{t("Default provider")}</Label>
        <Select
          id="default-provider"
          className="h-10 w-full min-w-0 rounded-md border border-border-strong bg-bg px-3 text-md text-fg"
          value={choice}
          onChange={(e) => setChoice(e.target.value)}
          data-testid="default-provider"
        >
          <option value="">{t("Instance provider")}</option>
          {cur !== null && !rows.some((p) => p.id === cur) && (
            <option value={cur}>{cur}</option>
          )}
          {rows.map((p) => (
            <option key={p.id} value={p.id}>{p.name} ({p.type.toUpperCase()})</option>
          ))}
        </Select>
        <span className="field-help">{t("Used when a sending domain selects no provider of its own.")}</span>
      </div>
      <ol className="order" aria-label={t("Provider resolution order, first match wins")}>
        <li><b>{t("Per request")}</b><span>{t("When an API call names a provider")}</span></li>
        <li><b>{t("Sending domain")}</b><span>{t("Provider chosen on Domains")}</span></li>
        <li data-on><b>{t("Project default")}</b><span>{rows.find((p) => p.id === choice)?.name ?? t("Not set")}</span></li>
        <li><b>{t("Instance fallback")}</b><span>{t("Configured in server environment")}</span></li>
      </ol>
      <div className="actions">
        <Button type="submit" data-testid="default-provider-save" disabled={body === null || save.isPending}>
          {save.isPending ? t("Saving…") : t("Save default provider")}
        </Button>
      </div>
    </form>
  );
}

/** The PATCH body for a changed default provider (`""` in the select means the instance provider), or null when unchanged. */
export function defaultProviderBody(cur: string | null | undefined, choice: string): Schemas["UpdateProjectRequest"] | null {
  const next = choice === "" ? null : choice;
  return next === (cur ?? null) ? null : { default_provider_id: next };
}

function AlertsTab() {
  const q = useAlertThresholds();
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={4} />;
  return <AlertForm cur={q.data} />;
}

const percent = (rate: number) => String(Number((rate * 100).toPrecision(12)));

function AlertForm({ cur }: { cur: Schemas["AlertThresholds"] }) {
  const save = useUpdateAlertThresholds();
  const curMin = String(cur.min_sample_size ?? 50);
  const [bounce, setBounce] = useState(percent(cur.bounce_rate));
  const [complaint, setComplaint] = useState(percent(cur.complaint_rate));
  const [minSample, setMinSample] = useState(curMin);
  const [emails, setEmails] = useState(cur.alert_emails.join(", "));
  const [webhook, setWebhook] = useState("");
  const [clear, setClear] = useState(false);
  const body: Schemas["AlertThresholdsUpdate"] = {};
  if (bounce !== percent(cur.bounce_rate)) body.bounce_rate = Number(bounce) / 100;
  if (complaint !== percent(cur.complaint_rate)) body.complaint_rate = Number(complaint) / 100;
  const minSampleNum = Number.parseInt(minSample, 10);
  const minSampleInvalid = !Number.isInteger(minSampleNum) || minSampleNum < 1 || minSampleNum > 100000;
  if (!minSampleInvalid && String(minSampleNum) !== curMin) body.min_sample_size = minSampleNum;
  const recipients = emails.split(",").map((email) => email.trim()).filter(Boolean);
  if (recipients.join(",") !== cur.alert_emails.join(",")) body.alert_emails = recipients;
  if (clear || webhook.trim()) body.alert_webhook_url = clear ? "" : webhook.trim();
  const changed = Object.keys(body).length > 0;
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!changed || save.isPending || recipients.length > 20 || minSampleInvalid) return;
    save.mutate(body, {
      onSuccess: (data) => {
        setEmails(data.alert_emails.join(", "));
        setBounce(percent(data.bounce_rate));
        setComplaint(percent(data.complaint_rate));
        setMinSample(String(data.min_sample_size ?? 50));
        setWebhook("");
        setClear(false);
        toast.success(t("Alerts updated"));
      },
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };
  return (
    <form className="twin" onSubmit={onSubmit}>
      <fieldset disabled={save.isPending} className="twin-main justify-items-start [&>.field]:w-full">
        <div className="field">
          <Label htmlFor="alert-bounce">{t("Bounce rate (%)")}</Label>
          <NumberField id="alert-bounce" step="any" min="0" max="100" required value={bounce} onChange={(e) => setBounce(e.target.value)} />
        </div>
        <div className="field">
          <Label htmlFor="alert-complaint">{t("Complaint rate (%)")}</Label>
          <NumberField id="alert-complaint" step="any" min="0" max="100" required value={complaint} onChange={(e) => setComplaint(e.target.value)} />
        </div>
        <div className="field">
          <Label htmlFor="alert-min-sample">{t("Minimum sample size")}</Label>
          <NumberField id="alert-min-sample" step="1" min="1" max="100000" required value={minSample} onChange={(e) => setMinSample(e.target.value)} data-testid="alert-min-sample" />
          <p className="field-help">{t("Rate alerts wait until at least this many live emails are sent in the window. SES simulator addresses (@simulator.amazonses.com) are excluded.")}</p>
        </div>
        {(Number(bounce) <= 0 || Number(complaint) <= 0) && <p role="alert">{t("Rates must be greater than zero.")}</p>}
        {minSampleInvalid && <p role="alert">{t("Minimum sample size must be between 1 and 100,000.")}</p>}
        <div className="field">
          <Label htmlFor="alert-emails">{t("Alert recipients (up to 20, comma separated)")}</Label>
          <Input id="alert-emails" type="email" multiple value={emails} onChange={(e) => setEmails(e.target.value)} />
          {recipients.length > 20 && <p role="alert">{t("Enter at most 20 addresses.")}</p>}
        </div>
        <div className="field">
          <Label htmlFor="alert-webhook">{t("Alert webhook URL")}</Label>
          <Input id="alert-webhook" autoComplete="new-password" type="password" maxLength={2048} value={webhook} disabled={clear}
            placeholder={cur.alert_webhook_url ? t("Leave blank to keep existing") : "https://…"} onChange={(e) => setWebhook(e.target.value)} />
          {cur.alert_webhook_url && (
            <div className="mt-1 flex items-center gap-2 text-sm">
              <Checkbox id="alert-clear-webhook" checked={clear} onCheckedChange={setClear} />
              <label htmlFor="alert-clear-webhook" className="cursor-pointer">{t("Remove configured webhook")}</label>
            </div>
          )}
        </div>
        <Button type="submit" disabled={!changed || recipients.length > 20 || Number(bounce) <= 0 || Number(complaint) <= 0 || minSampleInvalid}>
          {save.isPending ? t("Saving…") : t("Save alerts")}
        </Button>
      </fieldset>
      <AlertGlance bounce={bounce} complaint={complaint} />
    </form>
  );
}

function RetentionTab() {
  useLocale();
  const q = useRetentionSettings();
  if (q.isError) return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  if (!q.data) return <Loading rows={3} />;
  // key remounts the form when the saved values change, so drafts start from them.
  return <RetentionForm key={`${q.data.inbound_days}/${q.data.outbound_days}/${q.data.expire_attachments}`} cur={q.data} />;
}

function RetentionForm({ cur }: { cur: Retention }) {
  useLocale();
  const save = useUpdateRetentionSettings();
  const [inbound, setInbound] = useState(String(cur.inbound_days));
  const [outbound, setOutbound] = useState(String(cur.outbound_days));

  const [expire, setExpire] = useState(cur.expire_attachments ?? false);
  const body = retentionBody(cur, inbound, outbound, expire);
  const invalid = retentionInvalid(inbound, outbound);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success(t("Retention updated")),
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };

  return (
    <form className="twin" onSubmit={onSubmit} data-testid="retention-form">
      <div className="twin-main">
      <p className="sub">
        {t("A nightly sweeper deletes message bodies older than these windows while keeping metadata and event history. Expired raw inbound returns ")}<span className="mono">410 raw_expired</span>{t(". Set ")}<span className="mono">0</span>{t(" to expire bodies on the next sweep.")}
      </p>
      <div className="field">
        <Label htmlFor="retention-inbound">{t("Raw inbound days")}</Label>
        <NumberField id="retention-inbound" data-testid="retention-inbound" min={0} max={36500} step={1} value={inbound} onChange={(e) => setInbound(e.target.value)} />
      </div>
      <div className="field">
        <Label htmlFor="retention-outbound">{t("Outbound body days")}</Label>
        <NumberField id="retention-outbound" data-testid="retention-outbound" min={0} max={36500} step={1} value={outbound} onChange={(e) => setOutbound(e.target.value)} />
      </div>
      <div className="field">
        <div className="flex items-start gap-2 text-sm leading-normal">
          <Checkbox id="retention-expire-attachments" className="mt-0.5" checked={expire} onCheckedChange={setExpire} />
          <label htmlFor="retention-expire-attachments" className="cursor-pointer">{t("Expire outbound attachments with message bodies")}</label>
        </div>
        {expire && <p className="sub" role="status">{t("The next sweep permanently deletes existing files older than the outbound window. Attachment metadata stays available.")}</p>}
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">{t("Each window is a whole number of days from 0 to 36500.")}</span>
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="retention-save" disabled={body === null || save.isPending}>
          {save.isPending ? t("Saving…") : t("Save retention")}
        </Button>
        {body !== null && <CurlButton method="PATCH" path="/v1/settings/retention" body={body} />}
      </div>
      </div>
      <RetentionGlance inbound={inbound} outbound={outbound} />
    </form>
  );
}

function RateLimitsTab() {
  useLocale();
  const slug = useProject();
  const q = useProjectRateLimits(slug);
  if (q.isError) {
    // GET /v1/projects/{slug}/rate-limits is admin-only; other roles see why there is no form.
    if (q.error instanceof ApiError && q.error.status === 403) {
      return (
        <p className="sub" data-testid="rate-limits-admin-only">
          {t("Only project admins can see or change the rate limits.")}
        </p>
      );
    }
    return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  }
  if (!q.data) return <Loading rows={3} />;
  // key remounts the form when the saved values change, so drafts start from them.
  return <RateLimitsForm key={`${q.data.key_per_minute ?? ""}/${q.data.project_per_minute ?? ""}`} slug={slug} cur={q.data} />;
}

function RateLimitsForm({ slug, cur }: { slug: string; cur: RateLimits }) {
  useLocale();
  const save = useSetProjectRateLimits(slug);
  const [key, setKey] = useState(cur.key_per_minute === null ? "" : String(cur.key_per_minute));
  const [project, setProject] = useState(cur.project_per_minute === null ? "" : String(cur.project_per_minute));

  const body = rateLimitBody(key, project);
  const invalid = rateLimitInvalid(key, project);
  const changed = body !== null && rateLimitsChanged(cur, body);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || !changed || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success(t("Rate limits updated")),
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };

  return (
    <form className="twin" onSubmit={onSubmit} data-testid="rate-limits-form">
      <div className="twin-main">
      <p className="sub">
        {t("Overrides the server's requests-per-minute limits for this workspace. Leave blank for the instance default, or enter ")}<span className="mono">0</span>{t(" to turn off throttling for this project. Changes apply immediately on the next request.")}
      </p>
      <div className="field">
        <Label htmlFor="rate-limit-key">{t("Per API key")}</Label>
        <NumberField id="rate-limit-key" data-testid="rate-limit-key" min={0} step={1} placeholder={t("Instance default")} value={key} onChange={(e) => setKey(e.target.value)} />
      </div>
      <div className="field">
        <Label htmlFor="rate-limit-project">{t("Per project")}</Label>
        <NumberField id="rate-limit-project" data-testid="rate-limit-project" min={0} step={1} placeholder={t("Instance default")} value={project} onChange={(e) => setProject(e.target.value)} />
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">{t("Each override is empty (instance default) or a whole number of requests per minute from 0 up.")}</span>
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="rate-limits-save" disabled={!changed || save.isPending}>
          {save.isPending ? t("Saving…") : t("Save rate limits")}
        </Button>
      </div>
      </div>
      <RateGlance perKey={key} perProject={project} />
    </form>
  );
}

type Tracking = Schemas["TrackingSettings"];

const trackingHostRe = /^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/;

/** A blank domain clears the custom domain; anything else must be a hostname. */
export function trackingDomainValid(domain: string): boolean {
  const d = domain.trim().toLowerCase().replace(/\.$/, "");
  return d === "" || trackingHostRe.test(d);
}

export interface TrackingFlags {
  open: boolean;
  click: boolean;
  plaintext: boolean;
  metadata: boolean;
  requireConsent: boolean;
}

/** Only the fields that changed, or null when nothing changed. A blank domain field clears the stored one. */
export function trackingBody(cur: Tracking, flags: TrackingFlags, domain: string): Schemas["TrackingSettingsUpdate"] | null {
  const body: Schemas["TrackingSettingsUpdate"] = {};
  const active = flags.open || flags.click;
  const next: TrackingFlags = {
    open: flags.open,
    click: flags.click,
    plaintext: flags.click && flags.plaintext,
    metadata: active && flags.metadata,
    requireConsent: flags.requireConsent,
  };
  if (next.open !== cur.tracking_open) body.tracking_open = next.open;
  if (next.click !== cur.tracking_click) body.tracking_click = next.click;
  if (next.plaintext !== cur.tracking_plaintext) body.tracking_plaintext = next.plaintext;
  if (next.metadata !== cur.tracking_metadata) body.tracking_metadata = next.metadata;
  if (next.requireConsent !== cur.tracking_require_consent) body.tracking_require_consent = next.requireConsent;
  const cleaned = domain.trim().toLowerCase().replace(/\.$/, "");
  const cleanedNext = cleaned === "" ? null : cleaned;
  if (cleanedNext !== (cur.tracking_domain ?? null)) body.tracking_domain = cleanedNext;
  return Object.keys(body).length === 0 ? null : body;
}

function TrackingTab() {
  useLocale();
  const q = useTrackingSettings();
  if (q.isError) {
    if (q.error instanceof ApiError && q.error.status === 403) {
      return (
        <p className="sub" data-testid="tracking-admin-only">
          {t("Only project admins can see or change tracking settings.")}
        </p>
      );
    }
    return <ErrorState error={q.error} retry={() => void q.refetch()} />;
  }
  if (!q.data) return <Loading rows={3} />;
  return <TrackingForm key={`${q.data.tracking_open}/${q.data.tracking_click}/${q.data.tracking_plaintext}/${q.data.tracking_metadata}/${q.data.tracking_require_consent}/${q.data.tracking_domain ?? ""}/${q.data.tracking_domain_status}`} cur={q.data} />;
}

function TrackingForm({ cur }: { cur: Tracking }) {
  useLocale();
  const save = useUpdateTrackingSettings();
  const verify = useVerifyTrackingDomain();
  const [flags, setFlags] = useState<TrackingFlags>({
    open: cur.tracking_open,
    click: cur.tracking_click,
    plaintext: cur.tracking_plaintext,
    metadata: cur.tracking_metadata,
    requireConsent: cur.tracking_require_consent,
  });
  const [domain, setDomain] = useState(cur.tracking_domain ?? "");
  const setFlag = (name: keyof TrackingFlags, value: boolean) => setFlags((f) => ({ ...f, [name]: value }));
  const enabled = flags.open || flags.click;

  const body = trackingBody(cur, flags, domain);
  const invalid = !trackingDomainValid(domain);
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!body || invalid || save.isPending) return;
    save.mutate(body, {
      onSuccess: () => toast.success(t("Tracking settings updated")),
      onError: (err) => toast.error(t("Not saved"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };
  const onVerify = () => {
    if (verify.isPending) return;
    verify.mutate(undefined, {
      onSuccess: (d) => toast.success(d.tracking_domain_status === "verified" ? t("Tracking domain verified") : t("CNAME not pointing at herald yet"), { description: d.tracking_domain_status === "verified" ? undefined : t("Check the record below and try again.") }),
      onError: (err) => toast.error(t("Not checked"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  };

  return (
    <form className="twin" onSubmit={onSubmit} data-testid="tracking-form">
      <div className="twin-main">
      <p className="sub">
        {t("Every collection point is off by default for recipient privacy. Choose only what you need: nothing is recorded for a kind you have not enabled, and turning a kind off stops new hits from being stored.")}
      </p>
      <div className="field">
        <div className="flex items-center gap-2">
          <Checkbox id="tracking-open" checked={flags.open} onCheckedChange={(v) => setFlag("open", v)} data-testid="tracking-open" />
          <label className="field-label cursor-pointer" htmlFor="tracking-open">{t("Track opens")}</label>
        </div>
        <span className="field-help">{t("Injects a 1 px pixel into HTML mail to record email.opened. Apple Mail Privacy Protection and Gmail image proxies also load it, so opens are a best-effort signal, not proof a person read the message.")}</span>
      </div>
      <div className="field">
        <div className="flex items-center gap-2">
          <Checkbox id="tracking-click" checked={flags.click} onCheckedChange={(v) => setFlag("click", v)} data-testid="tracking-click" />
          <label className="field-label cursor-pointer" htmlFor="tracking-click">{t("Track clicks")}</label>
        </div>
        <span className="field-help">{t("Rewrites every HTML link and button anchor through the click redirect to record email.clicked. Links marked data-herald-no-track are left alone; data-herald-label names a link on the event. Spam-folder placement cannot be observed.")}</span>
      </div>
      <div className="field">
        <div className="flex items-center gap-2">
          <Checkbox id="tracking-plaintext" checked={flags.click && flags.plaintext} disabled={!flags.click} onCheckedChange={(v) => setFlag("plaintext", v)} data-testid="tracking-plaintext" />
          <label className="field-label cursor-pointer" htmlFor="tracking-plaintext">{t("Also rewrite plain-text links")}</label>
        </div>
        <span className="field-help">{t("With click tracking on, rewrites http(s) URLs in the plain-text part too; trailing punctuation stays intact.")}</span>
      </div>
      <div className="field">
        <div className="flex items-center gap-2">
          <Checkbox id="tracking-metadata" checked={enabled && flags.metadata} disabled={!enabled} onCheckedChange={(v) => setFlag("metadata", v)} data-testid="tracking-metadata" />
          <label className="field-label cursor-pointer" htmlFor="tracking-metadata">{t("Record client metadata")}</label>
        </div>
        <span className="field-help">{t("Adds a machine classification (bot, machine_kind: apple, gmail, generic) derived from the User-Agent to open and click events. No raw User-Agent or IP is stored.")}</span>
      </div>
      <div className="field">
        <div className="flex items-center gap-2">
          <Checkbox id="tracking-require-consent" checked={flags.requireConsent} onCheckedChange={(v) => setFlag("requireConsent", v)} data-testid="tracking-require-consent" />
          <label className="field-label cursor-pointer" htmlFor="tracking-require-consent">{t("Require recorded consent")}</label>
        </div>
        <span className="field-help">{t("Only inject open and click tracking when every recipient contact has a recorded granted consent for tracking.open and tracking.click. Refusal or withdrawal stops new hits, including for already-sent single-recipient links. Off by default.")}</span>
      </div>
      <p className="sub">{t("Per message: X-Herald-No-Track opts out; X-Herald-Track open=off,click=off narrows a single send. Per link: data-herald-no-track opts out and data-herald-label labels the click.")}</p>
      <div className="field">
        <Label htmlFor="tracking-domain">{t("Custom tracking domain")}</Label>
        <Input id="tracking-domain" data-testid="tracking-domain" type="text" autoComplete="off" placeholder="track.example.com" value={domain} onChange={(e) => setDomain(e.target.value)} />
        <span className="field-help">
          {t("Status:")} <span data-testid="tracking-domain-status">{cur.tracking_domain_status}</span>
          {cur.tracking_domain_checked_at ? <> · {t("checked")} <time title={cur.tracking_domain_checked_at}>{formatRelative(cur.tracking_domain_checked_at)}</time></> : null}
          {". "}{t("Leave empty to use the instance host.")}
        </span>
      </div>
      {invalid && (
        <p className="notice t-gules" role="alert">
          <span className="text">{t("The tracking domain must be a hostname such as track.example.com.")}</span>
        </p>
      )}
      {cur.tracking_target_host && domain.trim() !== "" && (
        <div className="field" data-testid="tracking-cname-help">
          <p className="sub">
            {t("Point a CNAME at herald, then verify: ")}<span className="mono">{domain.trim().toLowerCase().replace(/\.$/, "")} CNAME {cur.tracking_target_host}</span>{t(". Terminate TLS for the custom host at your proxy and forward it to herald; the same tracking endpoints answer there.")}
          </p>
        </div>
      )}
      {!cur.tracking_target_host && (
        <p className="sub" data-testid="tracking-no-public-url">
          {t("The instance has no public URL configured, so there is no tracking host for a CNAME to point at yet.")}
        </p>
      )}
      <div className="actions">
        <Button type="submit" data-testid="tracking-save" disabled={body === null || invalid || save.isPending}>
          {save.isPending ? t("Saving…") : t("Save tracking")}
        </Button>
        <Button type="button" variant="secondary" data-testid="tracking-verify" disabled={verify.isPending || (cur.tracking_domain ?? "") === ""} onClick={onVerify}>
          {verify.isPending ? t("Checking…") : t("Verify CNAME")}
        </Button>
        {body !== null && <CurlButton method="PATCH" path="/v1/settings/tracking" body={body} />}
      </div>
      </div>
      <LinkGlance enabled={enabled} host={cur.tracking_domain_status === "verified" ? domain.trim() : (cur.tracking_target_host ?? "")} />
    </form>
  );
}

/** An invite token is shown exactly once, at creation. */
function TokenNotice({ token }: { token: string }) {
  useLocale();
  return (
    <div className="notice" role="alert" data-testid="invite-token-notice">
      <div className="title"><KeyRound size={16} /> {t("Invite token - copy it now, it will not be shown again")}</div>
      <pre className="code mt-2">{token}</pre>
      <p className="subtle mt-2">
        {t("Send it to the invitee. They accept at ")}<span className="mono">POST /v1/invites/accept</span>{t(" with this token alone if they have no account yet, or signed in as the invited email. Herald stores only its hash; the invite expires in 7 days.")}
      </p>
    </div>
  );
}

function MemberRow({ member, callerRole, selfId }: { member: Member; callerRole: string; selfId: string }) {
  useLocale();
  const change = useUpdateMemberRole();
  const remove = useRemoveMember();
  const [confirm, setConfirm] = useState(false);
  const manage = canManageMember(callerRole, selfId, member);
  const isSelf = member.id === selfId;

  // SAFETY: the select only renders options whose values are Roles.
  const onSelectRole = (value: string) => onRole(value as Role);
  const onRole = (role: Role) =>
    change.mutate(
      { id: member.id, role },
      {
        onSuccess: () => toast.success(t("Role updated"), { description: t("{email} is now {role}.", { email: member.email, role: tText(role) }) }),
        onError: (err) => toast.error(t("Not updated"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
      },
    );
  const onRemove = () =>
    remove.mutate(member.id, {
      onSuccess: () => toast.success(t("Member removed"), { description: t("{email} no longer has access to this project.", { email: member.email }) }),
      onError: (err) => toast.error(t("Not removed"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });

  return (
    <tr className="member-row">
      <td data-label={t("Member")}>
        <div>
          {member.name}
          {isSelf && <> {" "}<span className="tag">{t("You")}</span></>}
        </div>
        <div className="subtle mono truncate">{member.email}</div>
      </td>
      <td data-label={t("Role")}>
        <Select
          className={roleSelectClass}
          aria-label={t("Role for {email}", { email: member.email })}
          data-testid={`member-role-${member.id}`}
          value={member.role}
          disabled={!manage || change.isPending}
          onChange={(e) => onSelectRole(e.target.value)}
        >
          {ROLES.map((r) => (
            <option key={r.value} value={r.value} disabled={r.value === "owner" && callerRole !== "owner"}>
              {tText(r.label)}
            </option>
          ))}
        </Select>
      </td>
      <td data-label={t("Joined")} data-sm="hide" className="whitespace-nowrap">
        <time title={member.created_at}>{formatRelative(member.created_at)}</time>
      </td>
      <td data-label="">
        {manage &&
          (confirm ? (
            <Button variant="danger" onClick={onRemove} disabled={remove.isPending} data-testid={`confirm-remove-member-${member.id}`}>
              <Trash2 />
              {remove.isPending ? t("Removing") : t("Confirm remove")}
            </Button>
          ) : (
            <Button variant="secondary" onClick={() => setConfirm(true)} data-testid={`remove-member-${member.id}`}>
              <Trash2 />
              {t("Remove")}
            </Button>
          ))}
      </td>
    </tr>
  );
}

function InviteRow({ invite }: { invite: Schemas["Invite"] }) {
  useLocale();
  const revoke = useRevokeInvite();
  const [confirm, setConfirm] = useState(false);
  const onRevoke = () =>
    revoke.mutate(invite.id, {
      onSuccess: () => toast.success(t("Invite revoked")),
      onError: (err) => toast.error(t("Not revoked"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
    });
  return (
    <tr className="invite-row">
      <td data-label={t("Email")} className="mono truncate">{invite.email}</td>
      <td data-label={t("Role")} className="capitalize">{tText(invite.role)}</td>
      <td data-label={t("Expires")} data-sm="hide" className="whitespace-nowrap">
        <time title={invite.expires_at}>{formatRelative(invite.expires_at)}</time>
      </td>
      <td data-label="">
        {confirm ? (
          <Button variant="danger" onClick={onRevoke} disabled={revoke.isPending} data-testid={`confirm-revoke-invite-${invite.id}`}>
            {revoke.isPending ? t("Revoking") : t("Confirm revoke")}
          </Button>
        ) : (
          <Button variant="secondary" onClick={() => setConfirm(true)} data-testid={`revoke-invite-${invite.id}`}>
            {t("Revoke")}
          </Button>
        )}
      </td>
    </tr>
  );
}

function MembersTab() {
  useLocale();
  const project = useProject();
  const me = useMe();
  const members = useMembers();
  const invites = useInvites();
  const create = useCreateInvite();
  const [token, setToken] = useState<string | null>(null);
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<Role>("developer");

  if (me.isError) return <ErrorState error={me.error} retry={() => void me.refetch()} />;
  if (members.isError) return <ErrorState error={members.error} retry={() => void members.refetch()} />;
  if (!me.data || !members.data) return <Loading rows={4} />;

  const selfId = me.data.user.id;
  const callerRole = me.data.projects.find((x) => x.slug === project)?.role ?? "";
  const admin = callerRole === "admin" || callerRole === "owner";
  const invitesForbidden = invites.error instanceof ApiError && invites.error.status === 403;
  const rows = members.data.data;
  const pending = invites.data?.data ?? [];
  const emailValid = /^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email.trim());

  // SAFETY: the select only renders options whose values are Roles.
  const onSelectInviteRole = (value: string) => setRole(value as Role);
  const onInvite = (e: FormEvent) => {
    e.preventDefault();
    if (!emailValid || create.isPending) return;
    create.mutate(
      { email: email.trim().toLowerCase(), role },
      {
        onSuccess: (d) => {
          setToken(d.token ?? null);
          setEmail("");
          toast.success(t("Invite created"), { description: t("Copy the token now; it is shown only once.") });
        },
        onError: (err) => toast.error(t("Not invited"), { description: err instanceof ApiError ? err.message : t("The request failed.") }),
      },
    );
  };

  return (
    <div>
      <p className="sub">
        {t("Everyone signed in to this project. Owners manage other owners; admins manage everyone else. Nobody can change their own role or remove themselves.")}
      </p>
      {rows.length === 0 ? (
        <Empty title={t("No members yet")}>
          <p>{t("A member of this project would be listed here.")}</p>
        </Empty>
      ) : (
        <table className="table table-stack" aria-label={t("Project members")} data-testid="members-table">
          <thead>
            <tr><th scope="col">{t("Member")}</th><th scope="col">{t("Role")}</th><th scope="col">{t("Joined")}</th><th scope="col"><span className="sr-only">{t("Actions")}</span></th></tr>
          </thead>
          <tbody>
            {rows.map((m) => (
              <MemberRow key={m.id} member={m} callerRole={callerRole} selfId={selfId} />
            ))}
          </tbody>
        </table>
      )}

      {admin && !invitesForbidden ? (
        <form onSubmit={onInvite} className="askbar mt-3" data-testid="invite-form">
          <div className="field">
            <Label htmlFor="invite-email">{t("Invite by email")}</Label>
            <Input id="invite-email" data-testid="invite-email" type="email" autoComplete="off" placeholder="name@example.com" value={email} onChange={(e) => setEmail(e.target.value)} />
          </div>
          <div className="field">
            <Label htmlFor="invite-role">{t("Role")}</Label>
            <Select id="invite-role" className={roleSelectClass} data-testid="invite-role" value={role} onChange={(e) => onSelectInviteRole(e.target.value)}>
              {ROLES.map((r) => (
                <option key={r.value} value={r.value} disabled={r.value === "owner" && callerRole !== "owner"}>
                  {tText(r.label)}
                </option>
              ))}
            </Select>
          </div>
          <div className="actions">
            <Button type="submit" data-testid="invite-send" disabled={!emailValid || create.isPending}>
              {create.isPending ? t("Inviting…") : t("Invite")}
            </Button>
          </div>
        </form>
      ) : (
        <p className="sub" data-testid="invites-admin-only">
          {t("Only project admins and owners can invite people and see pending invites.")}
        </p>
      )}
      {token && <TokenNotice token={token} />}

      <div className="role-key" aria-label={t("Role permissions")}>
        <span><b>{t("Owner")}</b>: {t("full control including project deletion")}</span>
        <span><b>{t("Admin")}</b>: {t("members, settings, and keys")}</span>
        <span><b>{t("Developer")}</b>: {t("send mail, domains, webhooks, and templates")}</span>
        <span><b>{t("Viewer")}</b>: {t("read-only logs and metrics")}</span>
      </div>

      {!invitesForbidden &&
        (invites.isError ? (
          <ErrorState error={invites.error} retry={() => void invites.refetch()} />
        ) : !invites.data ? (
          <Loading rows={2} />
        ) : pending.length === 0 ? (
          <p className="subtle mt-4" data-testid="invites-empty">{t("No pending invites.")}</p>
        ) : (
          <section className="section" aria-labelledby="pending-invites-heading">
            <div className="section-head">
              <h2 id="pending-invites-heading">{t("Pending invites")}</h2>
            </div>
            <table className="table table-stack" aria-label={t("Pending invites")} data-testid="invites-table">
              <thead>
                <tr><th scope="col">{t("Email")}</th><th scope="col">{t("Role")}</th><th scope="col">{t("Expires")}</th><th scope="col"><span className="sr-only">{t("Actions")}</span></th></tr>
              </thead>
              <tbody>
                {pending.map((inv) => (
                  <InviteRow key={inv.id} invite={inv} />
                ))}
              </tbody>
            </table>
          </section>
        ))}
    </div>
  );
}

const AUDIT_FILTERS: { value: string; label: string }[] = [
  { value: "", label: "All actions" },
  { value: "apikey.*", label: "API keys" },
  { value: "member.*", label: "Members" },
  { value: "project.*", label: "Project" },
  { value: "domain.*", label: "Domains" },
  { value: "webhook_endpoint.*", label: "Webhooks" },
  { value: "inbound_source.*", label: "Inbound sources" },
  { value: "provider.*", label: "Providers" },
  { value: "settings.*", label: "Settings" },
];

const AUDIT_ACTORS: { value: string; label: string }[] = [
  { value: "", label: "All actors" },
  { value: "user", label: "User" },
  { value: "api_key", label: "API key" },
];

/** One readable line for the recorded change: the target name, email or URL the audit row carries. */
function auditDetail(e: Schemas["AuditLogEntry"]): string {
  const d = e.data ?? {};
  for (const k of ["name", "email", "url"] as const) {
    const v = d[k];
    if (typeof v === "string" && v !== "") return v;
  }
  return e.detail ?? "";
}

function AuditTab() {
  useLocale();
  const project = useProject();
  const [type, setType] = useState("");
  const [actorType, setActorType] = useState("");
  const q = useAuditEvents(type, actorType);
  const verify = useVerifyAuditChain();
  const events = q.data?.pages.flatMap((pg) => pg.data) ?? [];
  const curl = `/v1/audit-log?limit=50${type ? `&type=${encodeURIComponent(type)}` : ""}${actorType ? `&actor_type=${encodeURIComponent(actorType)}` : ""}`;

  return (
    <div>
      <div className="actions">
        <Seg wrap value={type} options={AUDIT_FILTERS.map((f) => ({ value: f.value, label: tText(f.label) }))} onChange={setType} label={t("Filter audit log by action")} />
        <Seg wrap value={actorType} options={AUDIT_ACTORS.map((a) => ({ value: a.value, label: tText(a.label) }))} onChange={setActorType} label={t("Filter audit log by actor")} />
        <Button variant="secondary" size="sm" data-testid="audit-verify" disabled={verify.isPending} onClick={() => verify.mutate()}>
          {verify.isPending ? t("Verifying...") : t("Verify audit chain")}
        </Button>
        <CurlButton path={curl} />
      </div>
      {verify.data && (
        <div
          className={verify.data.ok ? "notice t-vert" : "notice t-gules"}
          role="status"
          data-testid="audit-verify-result"
        >
          <div className="title">
            <Mark status={verify.data.ok ? "verified" : "fail"} label="" />{" "}
            {verify.data.ok
              ? t("Audit chain intact: {count} records verified.", { count: formatNumber(verify.data.checked_records) })
              : t("Audit chain verification failed: {error}", { error: verify.data.error ?? t("unknown error") })}
          </div>
        </div>
      )}
      {verify.isError && (
        <p className="sub" role="alert" data-testid="audit-verify-error">
          {verify.error instanceof ApiError && verify.error.status === 403
            ? t("Verifying the audit chain needs an admin credential.")
            : t("Audit chain verification could not run.")}
        </p>
      )}
      {q.isError ? (
        q.error instanceof ApiError && q.error.status === 403 ? (
          <p className="sub" data-testid="audit-admin-only">
            {t("The audit log is available to project admins and owners; your role can open it from the API only with an admin credential.")}
          </p>
        ) : (
          <ErrorState error={q.error} retry={() => void q.refetch()} />
        )
      ) : !q.data ? (
        <Loading rows={4} />
      ) : events.length === 0 ? (
        <Empty title={t("No admin actions yet")}>
          <p>{`${t("No admin action has been recorded in this project")}${type || actorType ? t(" matching those filters") : ""}${t(". Keys, members, domains, providers, webhooks and settings changes appear here.")}`}</p>
        </Empty>
      ) : (
        <>
          <table className="table table-stack audit-log" aria-label={t("Audit log")} data-testid="audit-table">
            <colgroup>
              <col style={{ width: 92 }} />
              <col style={{ width: "29%" }} />
              <col style={{ width: "16%" }} />
              <col />
              <col style={{ width: "14%" }} />
              <col style={{ width: 168 }} />
            </colgroup>
            <thead>
              <tr><th scope="col">{t("When")}</th><th scope="col">{t("Action")}</th><th scope="col">{t("Target")}</th><th scope="col">{t("Detail")}</th><th scope="col">{t("Actor")}</th><th scope="col">{t("IP")}</th></tr>
            </thead>
            <tbody>
              {events.map((e) => {
                const route = routeForId(e.subject_id);
                const words = eventWords(e.type);
                return (
                  <tr key={e.id}>
                    <td data-label={t("When")} className="whitespace-nowrap"><time title={e.created_at}>{formatRelative(e.created_at)}</time></td>
                    <td data-label={t("Action")}>
                      <div className="two">
                        <span>{words.summary}</span>
                        {words.summary !== e.type && <span className="s mono">{e.type}</span>}
                      </div>
                    </td>
                    <td data-label={t("Target")} className="mono break-all">
                      {route ? <Link className="link" to={`/p/${project}/${route}`}>{e.subject_id}</Link> : e.subject_id}
                    </td>
                    <td data-label={t("Detail")}>{auditDetail(e)}</td>
                    <td data-label={t("Actor")}>{actorLabel(e) ?? "-"}</td>
                    <td data-label={t("IP")} className="mono whitespace-nowrap">{e.actor_ip ?? "-"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          {q.hasNextPage && (
            <div className="actions">
              <Button variant="secondary" data-testid="audit-more" disabled={q.isFetchingNextPage} onClick={() => void q.fetchNextPage()}>
                {q.isFetchingNextPage ? t("Loading…") : t("Load more audit rows")}
              </Button>
            </div>
          )}
        </>
      )}
    </div>
  );
}

export default function Settings() {
  useLocale();
  const [searchParams, setSearchParams] = useSearchParams();
  const raw = searchParams.get("tab");
  const tab: Tab = raw === "appearance" || raw === "instance" || raw === "security" || raw === "sovereignty" || raw === "members" || raw === "retention" || raw === "tracking" || raw === "rate-limits" || raw === "campaigns" || raw === "limits" || raw === "alerts" || raw === "audit" ? raw : "project";
  return (
    <div>
      <PageHead
        title={t("Settings")}
        sub={tab === "instance" ? t("Runtime instance configuration backed by the database and managed ENV file.") : tab === "security" ? t("Two-factor requirements, body encryption at rest, SIEM audit forwarding, and signed checkpoints.") : tab === "campaigns" ? t("Sender identity, unsubscribe footer, and safety limits required for bulk mail.") : tab === "limits" ? t("Monthly email caps, daily SMS and voice caps, and usage alerts for this project.") : tab === "alerts" ? t("Set bounce and complaint thresholds and choose where deliverability alerts go.") : tab === "sovereignty"
          ? t("Live audit of every subsystem and external dependency this instance relies on.")
          : tab === "retention"
          ? t("How long herald stores raw inbound mail and outbound message bodies.")
          : tab === "tracking"
            ? t("Opt-in open and click tracking and your custom tracking domain.")
            : tab === "rate-limits"
              ? t("Per-project request limits overriding instance defaults.")
              : tab === "audit"
                ? t("Every administrative change in this workspace, who made it, and from which IP.")
                : t("Workspace identity, default transport, and tenancy links.")}
        actions={tab === "instance" ? <CurlButton path="/v1/settings/instance" /> : tab === "security" ? <CurlButton path="/v1/settings/security" /> : tab === "sovereignty" ? <CurlButton path="/v1/instance/posture" /> : tab === "retention" ? <CurlButton path="/v1/settings/retention" /> : tab === "campaigns" ? <CurlButton path="/v1/settings/campaigns" /> : tab === "limits" ? <CurlButton path="/v1/settings/usage-limits" /> : undefined}
      />
      <div className="railed">
      <Tabs
        label={t("Settings sections")}
        idPrefix="settings-sections"
        value={tab}
        onChange={(next) => setSearchParams(next === "project" ? {} : { tab: next })}
        tabs={[
          { value: "project", label: t("Project") },
          { value: "appearance", label: t("Appearance") },
          { value: "instance", label: t("Instance") },
          { value: "security", label: t("Security") },
          { value: "sovereignty", label: t("Sovereignty") },
          { value: "members", label: t("Members") },
          { value: "retention", label: t("Retention") },
          { value: "tracking", label: t("Tracking") },
          { value: "rate-limits", label: t("Rate limits") },
          { value: "campaigns", label: t("Campaigns") },
          { value: "limits", label: t("Limits") },
          { value: "alerts", label: t("Alerts") },
          { value: "audit", label: t("Audit log") },
        ]}
      />
      <div role="tabpanel" id={`settings-sections-panel-${tab}`} aria-labelledby={`settings-sections-${tab}`}>
        {tab === "project" && <ProjectTab />}
        {tab === "appearance" && <AppearanceTab />}
        {tab === "instance" && <InstanceSettingsTab />}
        {tab === "security" && <SecuritySettingsTab />}
        {tab === "sovereignty" && <PosturePanel />}
        {tab === "members" && <MembersTab />}
        {tab === "retention" && <RetentionTab />}
        {tab === "tracking" && <TrackingTab />}
        {tab === "rate-limits" && <RateLimitsTab />}
        {tab === "campaigns" && <CampaignsTab />}
        {tab === "limits" && <UsageLimitsTab />}
        {tab === "alerts" && <AlertsTab />}
        {tab === "audit" && <AuditTab />}
      </div>
      </div>
    </div>
  );
}
